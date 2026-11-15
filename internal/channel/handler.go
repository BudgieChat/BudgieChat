package channel

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

type Handler struct {
	st       store.Store
	settings *settings.Store
	hub      *realtime.Hub
}

func NewHandler(st store.Store, settings *settings.Store, hub *realtime.Hub) *Handler {
	return &Handler{st: st, settings: settings, hub: hub}
}

// event is channel.updated (refetch the channel list), member.joined or member.left.
type event struct {
	Type      string `json:"type"`
	ChannelID int64  `json:"channel_id,string"`
	UserID    int64  `json:"user_id,string,omitempty"`
}

// toMembers sends e to the members of its channel and to extra users.
// It runs after commit; a failed lookup only costs the event, clients sync later.
func (h *Handler) toMembers(ctx context.Context, e event, extra ...int64) {
	ids, err := h.st.Channels().MemberIDs(ctx, e.ChannelID)
	if err != nil {
		slog.Warn("event not sent", "type", e.Type, "err", err)
		return
	}
	h.hub.ToUsers(append(ids, extra...), e)
}

var errNotFound = store.ErrNotFound

// fail writes 404 for errNotFound and 500 for the rest.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errNotFound) {
		httpx.NotFound(w)
		return
	}
	httpx.Internal(w, r, err)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	list, err := h.st.Channels().List(r.Context(), auth.FromContext(r.Context()).UserID)
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"channels": list})
}

// Browse lists the public channels of the workspace.
func (h *Handler) Browse(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	list, err := h.st.Channels().Public(r.Context(), s.WorkspaceID, s.UserID)
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"channels": list})
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(req.Name), "#"))
	if req.Kind == "" {
		req.Kind = "public"
	}
	if req.Kind != "public" && req.Kind != "private" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "kind must be public or private")
		return
	}
	if httpx.Blank(name) || utf8.RuneCountInString(name) > 80 {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "name must be 1 to 80 characters")
		return
	}
	if strings.ContainsFunc(name, httpx.Hidden) {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "name has characters that cannot be seen")
		return
	}

	ctx := r.Context()
	var c model.Channel
	err := h.st.Tx(ctx, func(tx store.Store) error {
		id, err := tx.Channels().Create(ctx, s.WorkspaceID, req.Kind, name, s.UserID)
		if err != nil {
			return err
		}
		if err := tx.Channels().AddMember(ctx, id, s.UserID, "mentions"); err != nil {
			return err
		}
		c, err = tx.Channels().Get(ctx, s.UserID, id)
		return err
	})
	if errors.Is(err, store.ErrConflict) {
		httpx.Error(w, http.StatusConflict, "name_taken", "a channel with this name already exists")
		return
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	h.hub.ToUsers([]int64{s.UserID}, event{Type: "channel.updated", ChannelID: c.ID})
	httpx.JSON(w, http.StatusCreated, c)
}

// lookup finds a channel the user may see. Private channels and dms of others are errNotFound.
func lookup(ctx context.Context, st store.Store, s auth.Session, id int64) (model.ChannelAccess, error) {
	in, err := st.Channels().Access(ctx, s.WorkspaceID, id, s.UserID)
	if err == nil && in.Kind != "public" && !in.Member {
		err = errNotFound
	}
	return in, err
}

// Join is for public channels only; private ones need an invite from a member.
func (h *Handler) Join(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var c model.Channel
	// in a transaction, so a session that ended meanwhile joins nothing (auth.Guard)
	err := h.st.Tx(r.Context(), func(tx store.Store) error {
		in, err := lookup(r.Context(), tx, s, id)
		if err == nil && in.Kind != "public" {
			err = errNotFound
		}
		if err == nil {
			err = tx.Channels().AddMember(r.Context(), id, s.UserID, "mentions")
		}
		if err == nil {
			c, err = tx.Channels().Get(r.Context(), s.UserID, id)
		}
		return err
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	h.toMembers(r.Context(), event{Type: "member.joined", ChannelID: id, UserID: s.UserID})
	httpx.JSON(w, http.StatusOK, c)
}

const dmFixed = "dm members are fixed; mute the dm instead"

// errors a transaction returns to pick the answer
var (
	errDMFixed   = errors.New(dmFixed)
	errNotMember = errors.New("not a member")
	errForbidden = errors.New("not admin or creator")
	errNoUser    = errors.New("no such user")
)

func (h *Handler) Leave(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	// in a transaction, so a session that ended meanwhile leaves nothing (auth.Guard)
	err := h.st.Tx(r.Context(), func(tx store.Store) error {
		in, err := lookup(r.Context(), tx, s, id)
		switch {
		case err != nil:
			return err
		case in.Kind == "dm":
			return errDMFixed
		}
		return tx.Channels().RemoveMember(r.Context(), id, s.UserID)
	})
	if errors.Is(err, errDMFixed) {
		httpx.Error(w, http.StatusBadRequest, "dm_members_fixed", dmFixed)
		return
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	h.hub.LeftChannel(s.UserID, id)
	h.toMembers(r.Context(), event{Type: "member.left", ChannelID: id, UserID: s.UserID}, s.UserID)
	w.WriteHeader(http.StatusNoContent)
}

// Members lists who is in a channel, for anyone who can read it.
func (h *Handler) Members(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	_, err := lookup(r.Context(), h.st, s, id)
	var ids []int64
	if err == nil {
		ids, err = h.st.Channels().MemberIDs(r.Context(), id)
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	out := make([]string, len(ids)) // [] and not null when empty
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"user_ids": out})
}

// AddMember lets a member bring someone into the channel.
func (h *Handler) AddMember(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		UserID httpx.ID `json:"user_id"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	// check and insert in one transaction, so a removal cannot land in between
	err := h.st.Tx(ctx, func(tx store.Store) error {
		in, err := lookup(ctx, tx, s, id)
		switch {
		case err != nil:
			return err
		case in.Kind == "dm":
			return errDMFixed
		case !in.Member:
			return errNotMember
		}
		n, err := tx.Users().CountActive(ctx, s.WorkspaceID, []int64{int64(req.UserID)})
		if err == nil && n == 0 {
			err = errNoUser
		}
		if err != nil {
			return err
		}
		return tx.Channels().AddMember(ctx, id, int64(req.UserID), "mentions")
	})
	switch {
	case errors.Is(err, errDMFixed):
		httpx.Error(w, http.StatusBadRequest, "dm_members_fixed", dmFixed)
		return
	case errors.Is(err, errNotMember):
		httpx.Error(w, http.StatusForbidden, "not_a_member", "join the channel first")
		return
	case errors.Is(err, errNoUser):
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "no such user")
		return
	case err != nil:
		fail(w, r, err)
		return
	}
	h.toMembers(ctx, event{Type: "member.joined", ChannelID: id, UserID: int64(req.UserID)})
	w.WriteHeader(http.StatusNoContent)
}

// RemoveMember is for admins and the person who made the channel.
func (h *Handler) RemoveMember(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	target, ok := httpx.PathID(w, r, "user_id")
	if !ok {
		return
	}
	ctx := r.Context()
	// in a transaction, so a remover whose session ends meanwhile removes nobody (auth.Guard)
	err := h.st.Tx(ctx, func(tx store.Store) error {
		in, err := lookup(ctx, tx, s, id)
		switch {
		case err != nil:
			return err
		case in.Kind == "dm":
			return errDMFixed
		case s.Role != "admin" && in.CreatedBy != s.UserID:
			return errForbidden
		}
		return tx.Channels().RemoveMember(ctx, id, target)
	})
	switch {
	case errors.Is(err, errDMFixed):
		httpx.Error(w, http.StatusBadRequest, "dm_members_fixed", dmFixed)
		return
	case errors.Is(err, errForbidden):
		httpx.Error(w, http.StatusForbidden, "forbidden", "only admins and the channel creator can remove people")
		return
	case err != nil:
		fail(w, r, err)
		return
	}
	h.hub.LeftChannel(target, id)
	h.toMembers(ctx, event{Type: "member.left", ChannelID: id, UserID: target}, target)
	w.WriteHeader(http.StatusNoContent)
}

// OpenDM returns the dm of this group of people, making it the first time.
func (h *Handler) OpenDM(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		UserIDs []httpx.ID `json:"user_ids"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if len(req.UserIDs) == 0 {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "user_ids is empty")
		return
	}
	others := make([]int64, len(req.UserIDs))
	for i, id := range req.UserIDs {
		others[i] = int64(id)
	}
	key, ids, err := DMKey(s.UserID, others, settings.Get[int](h.settings, s.WorkspaceID, "dm.max_members"))
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}

	ctx := r.Context()
	var id int64
	created := false
	// one transaction: someone deactivated meanwhile does not end up in a new dm.
	// A dm that is there opens as it is, deactivated members and all.
	err = h.st.Tx(ctx, func(tx store.Store) error {
		n, err := tx.Users().CountActive(ctx, s.WorkspaceID, ids)
		if err != nil {
			return err
		}
		if n != len(ids) {
			// only an old dm may open now: everyone must at least exist here, and not be the bot
			for _, uid := range ids {
				u, err := tx.Users().Get(ctx, uid)
				if errors.Is(err, store.ErrNotFound) || err == nil && (u.Bot || u.WorkspaceID != s.WorkspaceID) {
					return errNoUser
				}
				if err != nil {
					return err
				}
			}
		}
		id, created, err = tx.Channels().OpenDM(ctx, s.WorkspaceID, key, s.UserID, ids)
		if err == nil && created && n != len(ids) {
			err = errNoUser // rolls the new dm back
		}
		return err
	})
	if errors.Is(err, errNoUser) {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "some users do not exist or are deactivated")
		return
	}
	var c model.Channel
	if err == nil {
		c, err = h.st.Channels().Get(ctx, s.UserID, id)
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	if created {
		h.hub.ToUsers(ids, event{Type: "channel.updated", ChannelID: id})
	}
	httpx.JSON(w, http.StatusOK, c)
}

// Prefs is PATCH /api/channels/{id}/prefs {"notify_level": "all", "muted": true}; both optional.
// Muting drops the pushes still waiting for this channel.
func (h *Handler) Prefs(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		NotifyLevel *string `json:"notify_level"`
		Muted       *bool   `json:"muted"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if req.NotifyLevel != nil && *req.NotifyLevel != "all" && *req.NotifyLevel != "mentions" && *req.NotifyLevel != "none" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "notify_level must be all, mentions or none")
		return
	}
	ctx := r.Context()
	var c model.Channel
	err := h.st.Tx(ctx, func(tx store.Store) error {
		if err := tx.Channels().SetPrefs(ctx, id, s.UserID, req.NotifyLevel, req.Muted); err != nil {
			return err
		}
		if req.Muted != nil && *req.Muted {
			if err := tx.Notify().DropPending(ctx, s.UserID, id); err != nil {
				return err
			}
		}
		var err error
		c, err = tx.Channels().Get(ctx, s.UserID, id)
		return err
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	// the user's other devices fetch the list again
	h.hub.ToUsers([]int64{s.UserID}, event{Type: "channel.updated", ChannelID: id})
	httpx.JSON(w, http.StatusOK, c)
}
