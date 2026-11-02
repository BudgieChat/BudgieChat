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
	"sync"
	"time"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

type Handler struct {
	st       store.Store
	settings *settings.Store
	hub      *realtime.Hub
	files    file.Stores
	push     notify.Deliverer
	license  *license.Store

	// a message write and its events go together, one at a time, so events
	// reach the sockets in rev order and a sync cursor never skips one.
	// Markdown is parsed before it is taken.
	// ponytail: one lock for the server; per workspace when hosted
	pubMu sync.Mutex

	urgent urgentLimit

	// searches at a time: one can walk the whole FTS index, and with all 4 readers
	// taken every read waits, the session lookup too
	searching chan struct{}
}

func NewHandler(st store.Store, settings *settings.Store, hub *realtime.Hub, files file.Stores, push notify.Deliverer, lic *license.Store) *Handler {
	return &Handler{st: st, settings: settings, hub: hub, files: files, push: push, license: lic,
		searching: make(chan struct{}, 2)}
}

// locked runs f under pubMu. The unlock is deferred: a panic in f, which
// net/http recovers, must not leave every later write of the server waiting.
func (h *Handler) locked(f func()) {
	h.pubMu.Lock()
	defer h.pubMu.Unlock()
	f()
}

// publish sends message.new or message.updated to the channel members, after commit.
// The message is read again so the event has its current state. notify says
// which session of a user shows the notification.
func (h *Handler) publish(ctx context.Context, ws int64, typ string, rev, messageID int64, notify map[int64]int64) {
	// the write is committed: a client that hangs up now must not cost the others the event
	ctx = context.WithoutCancel(ctx)
	m, err := h.st.Messages().Get(ctx, messageID)
	var members []int64
	if err == nil {
		members, err = h.st.Channels().MemberIDs(ctx, m.ChannelID)
	}
	if err != nil {
		slog.Warn("event not sent", "type", typ, "err", err)
		return
	}
	h.hide(ws, &m)
	h.hub.Publish(members, map[string]any{"type": typ, "rev": rev, "message": m}, notify)
}

// hide drops the envelope of an encrypted message while the workspace's Pro
// is off: the data stays, clients show the message locked.
func (h *Handler) hide(ws int64, m *Message) {
	if m.E2E != nil && !h.license.On(ws, license.EncryptedDMs) {
		m.E2E, m.Locked = nil, true
	}
}

func (h *Handler) Send(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	channelID, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		ClientID string          `json:"client_id"`
		Body     string          `json:"body"`
		ParentID *httpx.ID       `json:"parent_id"`
		FileIDs  []httpx.ID      `json:"file_ids"`
		E2E      json.RawMessage `json:"e2e"` // an encrypted dm message; the body is then ""
		Urgent   bool            `json:"urgent"`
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
	env := envelope(req.E2E)
	if !h.checkBody(w, s.WorkspaceID, req.Body, len(req.FileIDs) > 0 || env != nil) || !h.checkEnvelope(w, s.WorkspaceID, req.Body, env) {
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
	var booked time.Time // a retry of a sent message books nothing
	if _, err := h.st.Messages().ByClientID(r.Context(), s.UserID, clientID); req.Urgent && err != nil {
		booked = time.Now()
		if wait := h.urgent.take(s.UserID, channelID, booked); wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			httpx.Error(w, http.StatusTooManyRequests, "urgent_too_soon", "one urgent message every 5 minutes in a dm")
			return
		}
	}
	m, rev, _, err := h.send(r.Context(), s, channelID, rootID, clientID, req.Body, fileIDs, env, httpx.HTTPS(r), req.Urgent)
	if !booked.IsZero() && (err != nil || rev == 0) {
		h.urgent.undo(s.UserID, channelID, booked)
	}
	if errors.Is(err, errCannotWrite) {
		h.cannotWrite(w, r, s, channelID)
		return
	}
	if errors.Is(err, errBadParent) || errors.Is(err, errBadFiles) || errors.Is(err, errUrgentNotDM) {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	if sealFailed(w, err) {
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	status := http.StatusOK
	if rev != 0 {
		status = http.StatusCreated
	}
	h.hide(s.WorkspaceID, &m)
	httpx.JSON(w, status, m)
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
	for i := range msgs {
		h.hide(s.WorkspaceID, &msgs[i])
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"messages": msgs, "has_more": hasMore})
}

// Replies is GET /api/messages/{id}/replies?after=<message_id>&limit=100: the root and a page
// of its replies, oldest first.
// Get is GET /api/messages/{id}: one message with the names a notification
// needs, for an app that got a push with only ids. channel is null when the
// user can read the channel without being in it.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	m, err := h.st.Messages().Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		httpx.NotFound(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	canRead, err := h.st.Channels().CanRead(ctx, s.WorkspaceID, m.ChannelID, s.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !canRead {
		httpx.NotFound(w)
		return
	}
	var channel *model.Channel
	if c, err := h.st.Channels().Get(ctx, s.UserID, m.ChannelID); err == nil {
		channel = &c
	} else if !errors.Is(err, store.ErrNotFound) {
		httpx.Internal(w, r, err)
		return
	}
	names, err := h.st.Users().Names(ctx, []int64{m.UserID})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	h.hide(s.WorkspaceID, &m)
	httpx.JSON(w, http.StatusOK, map[string]any{"message": m, "channel": channel, "sender_name": names[m.UserID]})
}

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
	h.hide(s.WorkspaceID, &root)
	for i := range list {
		h.hide(s.WorkspaceID, &list[i])
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"root": root, "replies": list, "has_more": hasMore})
}
