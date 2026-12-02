package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	seen  *deliveries
}

// deliveries remembers the delivery ids of the last day, so a retry or a
// redelivery from the sender posts once. Each webhook keeps its own newest
// perHook ids: one busy webhook cannot push out another's. Ids are hashed, so a
// long header costs no more than a short one.
// ponytail: in memory per process, a restart forgets them; a table if that bites
type deliveries struct {
	now     func() time.Time
	perHook int
	mu      sync.Mutex
	hooks   map[int64]*seenIDs
}

// seenIDs is a ring: when full, the oldest id goes.
type seenIDs struct {
	at    map[[32]byte]time.Time
	order []seenID
	next  int
}

type seenID struct {
	k  [32]byte
	at time.Time
}

const perHookDeliveries = 10_000 // under 1 MB for a webhook that fills it

func newDeliveries() *deliveries {
	return &deliveries{now: time.Now, perHook: perHookDeliveries, hooks: map[int64]*seenIDs{}}
}

// first marks the webhook's id and says whether it is new.
func (d *deliveries) first(hook int64, id string) bool {
	k, now := sha256.Sum256([]byte(id)), d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.hooks[hook]
	if r == nil {
		r = &seenIDs{at: map[[32]byte]time.Time{}}
		d.hooks[hook] = r
	}
	if t, ok := r.at[k]; ok && now.Sub(t) < 24*time.Hour {
		return false
	}
	r.at[k] = now
	if len(r.order) < d.perHook {
		r.order = append(r.order, seenID{k, now})
		return true
	}
	// the slot's id may be marked again since; then it is not this slot's to drop
	if old := r.order[r.next]; r.at[old.k] == old.at {
		delete(r.at, old.k)
	}
	r.order[r.next] = seenID{k, now}
	r.next = (r.next + 1) % d.perHook
	return true
}

// forget drops the id, for a delivery that was not posted: its retry must go through.
func (d *deliveries) forget(hook int64, id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r := d.hooks[hook]; r != nil {
		delete(r.at, sha256.Sum256([]byte(id)))
	}
}

// deliveryID is the id a sender keeps on retries; "" when it sends none or one
// too long to be real (they are uuids). GitHub's redeliver button keeps
// X-GitHub-Delivery too. Webhook-Id is Standard Webhooks, inside GitLab's
// signature, so it comes first there: an added unsigned header must not
// make a replay look new. Idempotency-Key is the same value, for older senders.
func deliveryID(kind string, h http.Header) string {
	keys := []string{"Webhook-Id", "Idempotency-Key"}
	if kind == "github" {
		keys = []string{"X-GitHub-Delivery"}
	}
	for _, k := range keys {
		if id := h.Get(k); id != "" {
			if len(id) > 128 {
				return ""
			}
			return id
		}
	}
	return ""
}

// hookJSON never has the token or the secret.
func hookJSON(h model.Webhook) map[string]any {
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	return map[string]any{"id": id(h.ID), "channel_id": id(h.ChannelID), "user_id": id(h.UserID), "name": h.Name,
		"has_secret": h.Secret != nil, "paused": h.Paused, "created_by": id(h.CreatedBy), "created_at": h.CreatedAt.UTC()}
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
	if msg := hookInvalid(int64(req.ChannelID), req.Name, req.Secret); msg != "" {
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
		if err := hookChannel(ctx, tx, s.WorkspaceID, int64(req.ChannelID), s.UserID); err != nil {
			return err
		}
		var err error
		hook, err = tx.Channels().CreateHook(ctx, s.WorkspaceID, int64(req.ChannelID), req.Name, hash, secret, s.UserID)
		return err
	})
	if hookFailed(w, r, err) {
		return
	}
	// the bot user is new to the workspace, like a joined user
	wh.userUpdated(r, hook.UserID)
	out := hookJSON(hook)
	out["token"] = token
	httpx.JSON(w, http.StatusCreated, out)
}

// update changes the name, the channel or the secret; a field left out stays,
// a secret of "" takes it off. The url stays the same.
func (wh *webhooks) update(w http.ResponseWriter, r *http.Request) {
	s, ctx := auth.FromContext(r.Context()), r.Context()
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		ChannelID *httpx.ID `json:"channel_id"`
		Name      *string   `json:"name"`
		Secret    *string   `json:"secret"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	list, err := wh.db.Channels().Hooks(ctx, s.WorkspaceID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	i := slices.IndexFunc(list, func(h model.Webhook) bool { return h.ID == id })
	if i < 0 {
		httpx.NotFound(w)
		return
	}
	old, hook := list[i], list[i]
	if req.ChannelID != nil {
		hook.ChannelID = int64(*req.ChannelID)
	}
	if req.Name != nil {
		hook.Name = strings.TrimSpace(*req.Name)
	}
	secret := ""
	if req.Secret != nil {
		secret, hook.Secret = *req.Secret, req.Secret
		if secret == "" {
			hook.Secret = nil
		}
	}
	if msg := hookInvalid(hook.ChannelID, hook.Name, secret); msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
		return
	}
	err = wh.db.Tx(ctx, func(tx store.Store) error {
		if hook.ChannelID != old.ChannelID {
			hook.Paused = false // hookChannel turns away an archived one
			if err := hookChannel(ctx, tx, s.WorkspaceID, hook.ChannelID, s.UserID); err != nil {
				return err
			}
		}
		return tx.Channels().UpdateHook(ctx, s.WorkspaceID, id, hook.ChannelID, hook.Name, hook.Secret)
	})
	if hookFailed(w, r, err) {
		return
	}
	if hook.Name != old.Name {
		wh.userUpdated(r, hook.UserID)
	}
	httpx.JSON(w, http.StatusOK, hookJSON(hook))
}

// hookInvalid is what is wrong with a webhook's fields, "" when nothing.
func hookInvalid(channel int64, name, secret string) string {
	switch {
	case channel == 0:
		return "channel_id is required"
	case httpx.Blank(name) || utf8.RuneCountInString(name) > 80:
		return "name must be 1 to 80 characters"
	case strings.ContainsFunc(name, httpx.Hidden):
		return "name has characters that cannot be seen"
	case utf8.RuneCountInString(secret) > 256:
		return "secret must be at most 256 characters"
	}
	return ""
}

// hookChannel says whether the admin may point a webhook at the channel.
func hookChannel(ctx context.Context, tx store.Store, ws, channel, user int64) error {
	a, err := tx.Channels().Access(ctx, ws, channel, user)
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
	return nil
}

// hookFailed writes the answer for err of create or update, and says whether there was one.
func hookFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.NotFound(w)
	case errors.Is(err, message.ErrHookClosed):
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "the channel is a dm, archived or encrypted")
	case err != nil:
		httpx.Internal(w, r, err)
	}
	return err != nil
}

// userUpdated tells the workspace about the bot user of a webhook.
func (wh *webhooks) userUpdated(r *http.Request, user int64) {
	u, err := wh.db.Users().Get(r.Context(), user)
	if err != nil {
		slog.Warn("event not sent", "type", "user.updated", "err", err)
		return
	}
	wh.hub.ToWorkspace(u.WorkspaceID, map[string]any{"type": "user.updated", "user": u})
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
		// a signing token signs; a secret token comes back as it is
		if h.Get("Webhook-Signature") != "" {
			return standardSigned(*secret, h, body, time.Now())
		}
		return subtle.ConstantTimeCompare([]byte(h.Get("X-Gitlab-Token")), []byte(*secret)) == 1
	case "sentry":
		return h.Get("Sentry-Hook-Resource") != "" && hmac.Equal([]byte(h.Get("Sentry-Hook-Signature")), []byte(sum))
	}
	return false
}

// standardSigned checks a Standard Webhooks signature: the hmac of id.timestamp.body,
// keyed with the base64 after whsec_, against any of the space separated v1,<base64>.
// A timestamp over 5 minutes off is turned away (the spec's advice); inside that,
// deliveries drop repeats of the id, which is signed too.
func standardSigned(secret string, h http.Header, body []byte, now time.Time) bool {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	id, at := h.Get("Webhook-Id"), h.Get("Webhook-Timestamp")
	ts, terr := strconv.ParseInt(at, 10, 64)
	if err != nil || len(key) == 0 || id == "" || terr != nil || now.Sub(time.Unix(ts, 0)).Abs() > 5*time.Minute {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + at + "."))
	mac.Write(body)
	want := []byte("v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	for _, sig := range strings.Fields(h.Get("Webhook-Signature")) {
		if hmac.Equal([]byte(sig), want) {
			return true
		}
	}
	return false
}

func plainText(w http.ResponseWriter, s string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(s))
}

// receive is POST /hooks/{token} and /hooks/{token}/{kind}. No session: the
// token is the key. A full bucket turns the request away before the body is
// read; only a signed request uses a token, so bad ones cannot drain it.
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
	if wait := wh.limit.wait(hook.WorkspaceID, hook.ID); wait > 0 {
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
	if wait := wh.limit.take(hook.WorkspaceID, hook.ID); wait > 0 {
		tooMany(w, wait)
		return
	}
	// 200, not an error: the sender did nothing wrong and must not retry
	delivery := ""
	if id := deliveryID(kind, r.Header); id != "" {
		delivery = id
		if !wh.seen.first(hook.ID, id) {
			plainText(w, "duplicate")
			return
		}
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
	if err != nil && delivery != "" {
		wh.seen.forget(hook.ID, delivery)
	}
	switch {
	case errors.Is(err, message.ErrHookClosed), errors.Is(err, store.ErrNotFound):
		httpx.NotFound(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		plainText(w, "ok")
	}
}
