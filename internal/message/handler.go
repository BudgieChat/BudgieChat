package message

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/markdown"
	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/store"
)

type Handler struct {
	st       store.Store
	settings *settings.Store
	cache    *markdown.Cache
	hub      *realtime.Hub
	disk     file.Disk
	push     notify.Deliverer
}

func NewHandler(st store.Store, settings *settings.Store, hub *realtime.Hub, disk file.Disk, push notify.Deliverer) *Handler {
	return &Handler{st: st, settings: settings, cache: markdown.NewCache(), hub: hub, disk: disk, push: push}
}

// publish sends message.new or message.updated to the channel members, after commit.
// The message is read again so the event has its current state. notify says
// which session of a user shows the notification.
func (h *Handler) publish(ctx context.Context, ws int64, typ string, rev, messageID int64, notify map[int64]int64) {
	m, err := h.st.Messages().Get(ctx, messageID)
	var members []int64
	if err == nil {
		members, err = h.st.Channels().MemberIDs(ctx, m.ChannelID)
	}
	if err != nil {
		slog.Warn("event not sent", "type", typ, "err", err)
		return
	}
	msgs := []Message{m}
	h.render(ws, msgs)
	h.hub.Publish(members, map[string]any{"type": typ, "rev": rev, "message": msgs[0]}, notify)
}

// render fills Rendered. A deleted message keeps its cache key, so it skips the cache.
func (h *Handler) render(ws int64, msgs []Message) {
	maxBytes := settings.Get[int](h.settings, ws, "render.cache_mb") << 20
	for i := range msgs {
		m := &msgs[i]
		if m.Deleted {
			m.Rendered = json.RawMessage("[]")
			continue
		}
		m.Rendered = h.cache.Render(m.ID, m.EditedAt, m.Body, maxBytes)
	}
}

func (h *Handler) Send(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	channelID, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		ClientID string     `json:"client_id"`
		Body     string     `json:"body"`
		ParentID *httpx.ID  `json:"parent_id"`
		FileIDs  []httpx.ID `json:"file_ids"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	clientID, ok := canonicalUUID(req.ClientID)
	if !ok {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "client_id must be a uuid")
		return
	}
	if max := settings.Get[int](h.settings, s.WorkspaceID, "upload.max_files_per_message"); len(req.FileIDs) > max {
		httpx.Error(w, http.StatusBadRequest, "too_many_files", "a message can have "+strconv.Itoa(max)+" files at most")
		return
	}
	// a message with files may have no text
	if !h.checkBody(w, s.WorkspaceID, req.Body, len(req.FileIDs) > 0) {
		return
	}
	fileIDs := make([]int64, len(req.FileIDs))
	for i, id := range req.FileIDs {
		fileIDs[i] = int64(id)
	}

	var rootID int64
	if req.ParentID != nil {
		rootID = int64(*req.ParentID)
	}
	m, rev, to, err := h.send(r.Context(), s, channelID, rootID, clientID, req.Body, fileIDs)
	if errors.Is(err, errCannotWrite) {
		h.cannotWrite(w, r, s, channelID)
		return
	}
	if errors.Is(err, errBadParent) || errors.Is(err, errBadFiles) {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	status := http.StatusOK
	if rev != 0 {
		status = http.StatusCreated
		h.publish(r.Context(), s.WorkspaceID, "message.new", rev, m.ID, to)
		if rootID != 0 {
			h.publish(r.Context(), s.WorkspaceID, "message.updated", rev, rootID, nil)
		}
	}
	msgs := []Message{m}
	h.render(s.WorkspaceID, msgs)
	httpx.JSON(w, status, msgs[0])
}

// checkBody writes a 400 and returns false for an empty or too long body.
func (h *Handler) checkBody(w http.ResponseWriter, ws int64, body string, emptyOK bool) bool {
	if !emptyOK && strings.TrimSpace(body) == "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "body is empty")
		return false
	}
	if max := settings.Get[int](h.settings, ws, "message.max_chars"); utf8.RuneCountInString(body) > max {
		httpx.Error(w, http.StatusBadRequest, "too_long", "message is longer than "+strconv.Itoa(max)+" characters")
		return false
	}
	return true
}

// cannotWrite tells a reader of a public channel to join; for everyone else the channel does not exist.
func (h *Handler) cannotWrite(w http.ResponseWriter, r *http.Request, s auth.Session, channelID int64) {
	canRead, err := h.st.Channels().CanRead(r.Context(), s.WorkspaceID, channelID, s.UserID)
	switch {
	case err != nil:
		httpx.Internal(w, r, err)
	case canRead:
		httpx.Error(w, http.StatusForbidden, "not_a_member", "join the channel first")
	default:
		httpx.NotFound(w)
	}
}

// List is GET /api/channels/{id}/messages?before=<message_id>&limit=50.
// Top level messages only, oldest first inside the page.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	channelID, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	canRead, err := h.st.Channels().CanRead(ctx, s.WorkspaceID, channelID, s.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !canRead {
		httpx.NotFound(w)
		return
	}

	q := r.URL.Query()
	limit := 50
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 100 {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", "limit must be 1 to 100")
			return
		}
	}
	before := int64(math.MaxInt64)
	if v := q.Get("before"); v != "" {
		// the cursor is a message id; its seq is found by primary key
		id, _ := strconv.ParseInt(v, 10, 64)
		before, err = h.st.Messages().SeqOf(ctx, id, channelID)
		if errors.Is(err, store.ErrNotFound) {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", "before is not a message of this channel")
			return
		}
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
	}

	msgs, err := h.st.Messages().Page(ctx, channelID, before, limit+1)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	hasMore := len(msgs) > limit
	if hasMore {
		msgs = msgs[:limit]
	}
	slices.Reverse(msgs)
	h.render(s.WorkspaceID, msgs)
	httpx.JSON(w, http.StatusOK, map[string]any{"messages": msgs, "has_more": hasMore})
}

// Replies is GET /api/messages/{id}/replies?after=<message_id>&limit=100: the root and a page
// of its replies, oldest first.
func (h *Handler) Replies(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	rootID, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	root, err := h.st.Messages().Get(ctx, rootID)
	if errors.Is(err, store.ErrNotFound) {
		httpx.NotFound(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	canRead, err := h.st.Channels().CanRead(ctx, s.WorkspaceID, root.ChannelID, s.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !canRead || root.ParentID != nil {
		httpx.NotFound(w)
		return
	}

	q := r.URL.Query()
	limit := 100
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 100 {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", "limit must be 1 to 100")
			return
		}
	}
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	list, err := h.st.Messages().Replies(ctx, rootID, after, limit+1)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	hasMore := len(list) > limit
	if hasMore {
		list = list[:limit]
	}
	roots := []Message{root}
	h.render(s.WorkspaceID, roots)
	h.render(s.WorkspaceID, list)
	httpx.JSON(w, http.StatusOK, map[string]any{"root": roots[0], "replies": list, "has_more": hasMore})
}
