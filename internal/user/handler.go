package user

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// User is what clients see.
type User = model.User

type Handler struct {
	st       store.Store
	settings *settings.Store
	limiter  *limiter
	// passwords counts wrong passwords of logged in users apart from logins, so
	// a flood of login attempts cannot fill its buckets
	passwords *limiter
	decoding  sem // avatar decodes at once: one at the largest avatar.max_px takes about 250 MB
	hub       *realtime.Hub
	files     file.Stores
	license   *license.Store
	setup     string // the code Setup asks for; empty refuses every setup
	// Wake starts the background jobs now; a job in the database is found without it too
	Wake func()
}

func NewHandler(st store.Store, settings *settings.Store, hub *realtime.Hub, files file.Stores, lic *license.Store, setupCode string) *Handler {
	return &Handler{st: st, settings: settings, limiter: newLimiter(loginBuckets), passwords: newLimiter(1 << 14), decoding: newSem(2), hub: hub, files: files,
		license: lic, setup: setupCode, Wake: func() {}}
}

// updated tells the workspace that a user changed: joined, came back or left.
func (h *Handler) updated(ctx context.Context, ws, id int64) {
	u, err := h.st.Users().Get(ctx, id)
	if err != nil {
		slog.Warn("event not sent", "type", "user.updated", "err", err)
		return
	}
	h.hub.ToWorkspace(ws, map[string]any{"type": "user.updated", "user": u})
}

// Logout ends this session only; its sockets close too.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	if err := h.st.Sessions().Delete(r.Context(), s.ID); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	h.hub.KickSession(s.UserID, s.ID)
	auth.ClearCookie(w)
	// private files are cached for a year and the web client keeps the user's
	// keys in local storage; the next person on this browser must get neither.
	// Forced logouts (reset, idle) keep the keys: they come back with the login.
	w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	w.WriteHeader(http.StatusNoContent)
}

// clientLimits are the settings clients need before they upload or send.
var clientLimits = []string{
	"upload.max_file_mb", "upload.max_files_per_message", "upload.image_max_px",
	"avatar.max_kb", "avatar.max_px", "message.max_chars", "dm.max_members",
}

func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	u, err := h.st.Users().Get(r.Context(), s.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	ws, err := h.st.Workspaces().Get(r.Context(), s.WorkspaceID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	limits := map[string]int{}
	for _, key := range clientLimits {
		limits[key] = settings.Get[int](h.settings, s.WorkspaceID, key)
	}
	httpx.JSON(w, http.StatusOK, struct {
		User
		Workspace model.Workspace `json:"workspace"`
		Limits    map[string]int  `json:"limits"`
		License   *license.Info   `json:"license"`   // null without one
		ProBuild  bool            `json:"pro_build"` // the binary has the Pro module
		Privacy   bool            `json:"privacy"`   // the server has reports, deletion and export
	}{u, ws, limits, h.license.Info(s.WorkspaceID), h.license.Built(), true})
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	users, err := h.st.Users().List(r.Context(), auth.FromContext(r.Context()).WorkspaceID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"users": users})
}

var errNotFound = store.ErrNotFound

// Deactivate is for admins. The user keeps their memberships but loses sessions and pending pushes.
// An invite to the same email brings the account back.
func (h *Handler) Deactivate(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	// also makes sure the workspace keeps at least one admin
	if id == s.UserID {
		httpx.Error(w, http.StatusBadRequest, "cannot_deactivate_self", "you cannot deactivate yourself")
		return
	}
	ctx := r.Context()
	err := h.st.Tx(ctx, func(tx store.Store) error {
		if err := tx.Users().Deactivate(ctx, s.WorkspaceID, id); err != nil {
			return err
		}
		if err := tx.Sessions().DeleteForUser(ctx, id, 0); err != nil {
			return err
		}
		return tx.Notify().DropForUser(ctx, id)
	})
	if err == nil {
		h.hub.Kick(id, 0)
		h.updated(ctx, s.WorkspaceID, id)
	}
	done(w, r, err)
}

// done writes 204, 404 or 500.
func done(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errNotFound):
		httpx.NotFound(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// PatchMe is PATCH /api/me {"display_name": "...", "nick": "...", "title": "...",
// "dnd": {"until": "2026-10-15T08:00:00Z", "mode": ""}}. All are optional;
// "title": null or blank clears it, "dnd": null ends do not disturb, a dnd without
// until lasts until then. A mode other than "" needs Pro. Answers like GET /api/me.
func (h *Handler) PatchMe(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		DisplayName *string         `json:"display_name"`
		Nick        json.RawMessage `json:"nick"`
		Title       json.RawMessage `json:"title"`
		DND         json.RawMessage `json:"dnd"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if req.DisplayName != nil {
		*req.DisplayName = strings.TrimSpace(*req.DisplayName)
		if msg := checkName(*req.DisplayName); msg != "" {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
			return
		}
	}
	var nick *string // nil: unchanged
	if len(req.Nick) > 0 {
		var n *string
		if json.Unmarshal(req.Nick, &n) != nil || n == nil {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", "nick must be a string")
			return
		}
		*n = normNick(*n)
		if msg := checkNick(*n); msg != "" {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
			return
		}
		nick = n
	}
	setTitle := len(req.Title) > 0
	var title *string // null clears it
	if setTitle {
		if json.Unmarshal(req.Title, &title) != nil {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", "title must be a string or null")
			return
		}
		if title != nil {
			*title = strings.TrimSpace(*title)
			if httpx.Blank(*title) {
				title = nil
			} else if msg := checkTitle(*title); msg != "" {
				httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
				return
			}
		}
	}
	setDND := len(req.DND) > 0
	var dnd *model.DND // null ends it
	if setDND && json.Unmarshal(req.DND, &dnd) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", `dnd must be {"until": "2026-10-15T08:00:00Z", "mode": ""} or null`)
		return
	}
	now := time.Now()
	if dnd != nil && dnd.Until != nil && !dnd.Until.After(now) {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "dnd until must be in the future")
		return
	}
	if dnd != nil && dnd.Mode != "" && h.license.DNDRule(s.WorkspaceID, dnd) == nil {
		httpx.Error(w, http.StatusForbidden, "license_required", "this do not disturb mode needs Budgie Pro")
		return
	}
	ctx := r.Context()
	err := h.st.Tx(ctx, func(tx store.Store) error {
		// their own nick again is a no-op, not a clash
		if nick != nil {
			if err := nickFree(ctx, tx, s.WorkspaceID, *nick, s.UserID); err != nil {
				return err
			}
		}
		if !setDND {
			return tx.Users().Update(ctx, s.UserID, req.DisplayName, nick, setTitle, title, false, nil)
		}
		if dnd != nil {
			dnd.Since = now
			// a new end time keeps a running mode's cycle where it is
			if old, err := tx.Users().Get(ctx, s.UserID); err != nil {
				return err
			} else if o := old.DND; o != nil && o.Mode == dnd.Mode && (o.Until == nil || o.Until.After(now)) {
				dnd.Since = o.Since
			}
		}
		if err := tx.Users().Update(ctx, s.UserID, req.DisplayName, nick, setTitle, title, true, dnd); err != nil {
			return err
		}
		// held jobs go in a digest now, or wait again under the new dnd
		return tx.Notify().Release(ctx, s.UserID, now)
	})
	if errors.Is(err, errNickTaken) {
		nickTaken(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	h.updated(ctx, s.WorkspaceID, s.UserID)
	h.Me(w, r)
}
