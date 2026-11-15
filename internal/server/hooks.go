package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/message"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// webhooks are the admin api of incoming webhooks and /hooks/{token}, where they post.
type webhooks struct {
	db    store.Store
	hub   *realtime.Hub
	msgs  *message.Handler
	limit *writeLimit
}

// hookJSON never has the token or the secret.
func hookJSON(h model.Webhook) map[string]any {
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	return map[string]any{"id": id(h.ID), "channel_id": id(h.ChannelID), "user_id": id(h.UserID), "name": h.Name,
		"has_secret": h.Secret != nil, "created_by": id(h.CreatedBy), "created_at": h.CreatedAt.UTC()}
}

func (wh *webhooks) list(w http.ResponseWriter, r *http.Request) {
	list, err := wh.db.Channels().Hooks(r.Context(), auth.FromContext(r.Context()).WorkspaceID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	out := make([]map[string]any, len(list))
	for i, h := range list {
		out[i] = hookJSON(h)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"webhooks": out})
}

// create makes the webhook and its bot user; the token is in this answer only.
func (wh *webhooks) create(w http.ResponseWriter, r *http.Request) {
	s, ctx := auth.FromContext(r.Context()), r.Context()
	var req struct {
		ChannelID httpx.ID `json:"channel_id"`
		Name      string   `json:"name"`
		Secret    string   `json:"secret"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	msg := ""
	switch {
	case req.ChannelID == 0:
		msg = "channel_id is required"
	case httpx.Blank(req.Name) || utf8.RuneCountInString(req.Name) > 80:
		msg = "name must be 1 to 80 characters"
	case strings.ContainsFunc(req.Name, httpx.Hidden):
		msg = "name has characters that cannot be seen"
	case utf8.RuneCountInString(req.Secret) > 256:
		msg = "secret must be at most 256 characters"
	}
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
		return
	}
	var secret *string
	if req.Secret != "" {
		secret = &req.Secret
	}
	token, hash := auth.NewToken()
	var hook model.Webhook
	err := wh.db.Tx(ctx, func(tx store.Store) error {
		a, err := tx.Channels().Access(ctx, s.WorkspaceID, int64(req.ChannelID), s.UserID)
		if err != nil {
			return err
		}
		// a channel the admin cannot see is not there
		if a.Kind != "public" && !a.Member {
			return store.ErrNotFound
		}
		if a.Kind == "dm" || a.Archived || a.Encrypted {
			return message.ErrHookClosed
		}
		hook, err = tx.Channels().CreateHook(ctx, s.WorkspaceID, int64(req.ChannelID), req.Name, hash, secret, s.UserID)
		return err
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.NotFound(w)
		return
	case errors.Is(err, message.ErrHookClosed):
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "the channel is a dm, archived or encrypted")
		return
	case err != nil:
		httpx.Internal(w, r, err)
		return
	}
	// the bot user is new to the workspace, like a joined user
	if u, err := wh.db.Users().Get(ctx, hook.UserID); err != nil {
		slog.Warn("event not sent", "type", "user.updated", "err", err)
	} else {
		wh.hub.ToWorkspace(s.WorkspaceID, map[string]any{"type": "user.updated", "user": u})
	}
	out := hookJSON(hook)
	out["token"] = token
	httpx.JSON(w, http.StatusCreated, out)
}

// token gives the webhook a new token; the old url stops working.
func (wh *webhooks) token(w http.ResponseWriter, r *http.Request) {
	ws := auth.FromContext(r.Context()).WorkspaceID
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	token, hash := auth.NewToken()
	err := wh.db.Tx(r.Context(), func(tx store.Store) error { return tx.Channels().SetHookToken(r.Context(), ws, id, hash) })
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.NotFound(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		httpx.JSON(w, http.StatusOK, map[string]any{"token": token})
	}
}

func (wh *webhooks) delete(w http.ResponseWriter, r *http.Request) {
	ws := auth.FromContext(r.Context()).WorkspaceID
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	err := wh.db.Tx(r.Context(), func(tx store.Store) error { return tx.Channels().DeleteHook(r.Context(), ws, id) })
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.NotFound(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// hookSigned checks the signature of the senders that sign, when the webhook has a
// secret. With a secret, a kind that cannot be signed (slack, "", Sentry's legacy
// plugin) never passes.
func hookSigned(kind string, secret *string, h http.Header, body []byte) bool {
	if secret == nil {
		return true
	}
	mac := hmac.New(sha256.New, []byte(*secret))
	mac.Write(body)
	sum := hex.EncodeToString(mac.Sum(nil))
	switch kind {
	case "github":
		return hmac.Equal([]byte(h.Get("X-Hub-Signature-256")), []byte("sha256="+sum))
	case "gitlab":
		return subtle.ConstantTimeCompare([]byte(h.Get("X-Gitlab-Token")), []byte(*secret)) == 1
	case "sentry":
		return h.Get("Sentry-Hook-Resource") != "" && hmac.Equal([]byte(h.Get("Sentry-Hook-Signature")), []byte(sum))
	}
	return false
}

func plainText(w http.ResponseWriter, s string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(s))
}

// receive is POST /hooks/{token} and /hooks/{token}/{kind}. No session: the
// token is the key. The limit comes before the body is read.
func (wh *webhooks) receive(w http.ResponseWriter, r *http.Request) {
	ctx, kind := r.Context(), r.PathValue("kind")
	if _, ok := hookFormats[kind]; !ok {
		httpx.NotFound(w)
		return
	}
	hook, err := wh.db.Channels().Hook(ctx, auth.Hash(r.PathValue("token")))
	if errors.Is(err, store.ErrNotFound) {
		httpx.NotFound(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err) // logs the route, never the path with the token
		return
	}
	if wait := wh.limit.take(hook.WorkspaceID, hook.ID); wait > 0 {
		tooMany(w, wait)
		return
	}
	// as in httpx.Decode: 1 MB, and a slow sender does not hold the connection
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(30 * time.Second))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if _, big := errors.AsType[*http.MaxBytesError](err); big {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "too_large", "body is over 1 MB")
		return
	}
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "the body could not be read")
		return
	}
	// the signature covers the raw body, form or not
	if !hookSigned(kind, hook.Secret, r.Header, body) {
		httpx.Error(w, http.StatusUnauthorized, "bad_signature", "the signature does not match the webhook's secret")
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "application/x-www-form-urlencoded" {
		// curl -d sends raw json as a form, so without a payload the body is the json
		if form, _ := url.ParseQuery(string(body)); form.Get("payload") != "" {
			body = []byte(form.Get("payload"))
		}
	}
	text, err := formatHook(kind, r.Header, body)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	if text == "" {
		plainText(w, "ignored")
		return
	}
	err = wh.msgs.WriteHook(ctx, hook.WorkspaceID, hook.ChannelID, hook.UserID, text)
	switch {
	case errors.Is(err, message.ErrHookClosed), errors.Is(err, store.ErrNotFound):
		httpx.NotFound(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		plainText(w, "ok")
	}
}
