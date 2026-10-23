package user

import (
	"bytes"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// proven checks the auth_key of the session's user and writes the error when it
// is wrong. Wrong tries are limited like logins: a stolen session must not be
// able to guess the password, which opens the user's keys.
func (h *Handler) proven(w http.ResponseWriter, r *http.Request, authKey []byte) (User, model.Login, bool) {
	s := auth.FromContext(r.Context())
	ctx := r.Context()
	key := "pw|" + strconv.FormatInt(s.UserID, 10)
	now := time.Now()
	// counted before the check, so tries sent at once cannot all pass; a right
	// one takes back only its own count, so the user's own logins do not clear
	// what someone else tried with a stolen session
	if !h.passwords.take(key, settings.Get[int](h.settings, s.WorkspaceID, "auth.login_attempts_per_15m"), now) {
		httpx.Error(w, http.StatusTooManyRequests, "too_many_attempts", "too many wrong passwords, try again later")
		return User{}, model.Login{}, false
	}
	u, err := h.st.Users().Get(ctx, s.UserID)
	var l model.Login
	if err == nil {
		l, err = h.st.Users().Login(ctx, u.Email)
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return User{}, model.Login{}, false
	}
	if !credMatches(string(l.PasswordHash), authKey) {
		httpx.Error(w, http.StatusForbidden, "wrong_password", "the password is wrong")
		return User{}, model.Login{}, false
	}
	h.passwords.refund(key, now)
	return u, l, true
}

// MyKeys is POST /api/me/keys {auth_key}: every key pair of the user, oldest
// first, with the secret keys sealed by the current password where it still
// opens them. A sealed key is something to guess the password against offline,
// so it needs the password, not only the session.
func (h *Handler) MyKeys(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AuthKey string `json:"auth_key"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	authKey, ok := b64(req.AuthKey, keyLen)
	if !ok {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "auth_key must be 32 bytes, base64")
		return
	}
	u, l, ok := h.proven(w, r, authKey)
	if !ok {
		return
	}
	keys, err := h.st.Keys().List(r.Context(), u.ID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// a new password may have committed since the check: its keys must not go
	// to someone who knew only the old one
	if cur, err := h.st.Users().Login(r.Context(), u.Email); err != nil || !bytes.Equal(cur.PasswordHash, l.PasswordHash) {
		httpx.Error(w, http.StatusForbidden, "wrong_password", "the password is wrong")
		return
	}
	if keys == nil {
		keys = []model.Key{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"keys": keys})
}

// UserKeys is GET /api/users/{id}/keys: someone's public keys, oldest first,
// for checking the signatures of their old messages.
func (h *Handler) UserKeys(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	u, err := h.st.Users().Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && u.WorkspaceID != s.WorkspaceID {
		httpx.NotFound(w)
		return
	}
	keys, err := h.st.Keys().List(ctx, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	out := []model.Key{}
	for _, k := range keys {
		k.Locked = nil // never anyone else's
		out = append(out, k)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"keys": out})
}

// LockKey is PUT /api/me/keys/{kid} {"auth_key","locked"}: after a reset, a
// device that still holds an old key seals it with the new password, so every
// device of the user opens the old messages again. Only a kid nothing opens
// takes it. It needs the password: with a session alone, junk written there
// would block the real key and make clients take it for not lost, so nobody
// would ask the other members for its messages.
func (h *Handler) LockKey(w http.ResponseWriter, r *http.Request) {
	kid, ok := httpx.PathID(w, r, "kid")
	if !ok {
		return
	}
	var req struct {
		AuthKey string `json:"auth_key"`
		Locked  string `json:"locked"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	authKey, okKey := b64(req.AuthKey, keyLen)
	if _, ok := b64(req.Locked, -1); !ok || !okKey {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "auth_key must be 32 bytes and locked base64")
		return
	}
	if _, _, ok := h.proven(w, r, authKey); !ok {
		return
	}
	s := auth.FromContext(r.Context())
	done(w, r, h.st.Tx(r.Context(), func(tx store.Store) error {
		return tx.Keys().Lock(r.Context(), s.UserID, kid, req.Locked)
	}))
}

// maxPins is the size of the sealed pins: a few hundred people's keys.
const maxPins = 64 << 10

// Pins is GET /api/me/pins: the keys the user pinned and verified, sealed by
// their client, so a new device does not trust every key from scratch.
func (h *Handler) Pins(w http.ResponseWriter, r *http.Request) {
	pins, err := h.st.Users().Pins(r.Context(), auth.FromContext(r.Context()).UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	var out *string
	if pins != "" {
		out = &pins
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"pins": out})
}

// PutPins is PUT /api/me/pins {"pins": "<sealed>"}.
func (h *Handler) PutPins(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pins string `json:"pins"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if len(req.Pins) > maxPins {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "pins are too long")
		return
	}
	s := auth.FromContext(r.Context())
	done(w, r, h.st.Tx(r.Context(), func(tx store.Store) error {
		return tx.Users().SetPins(r.Context(), s.UserID, req.Pins)
	}))
}

var errWrongPassword = errors.New("wrong password")

// ChangePassword is POST /api/me/password. The client opened the user's keys
// with the old password and sends them sealed again with the new one; a kid it
// leaves out cannot be opened any more. Messages are not touched. Other
// sessions end, and a reset link the user had stops working.
func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		OldAuthKey string            `json:"old_auth_key"`
		AuthKey    string            `json:"auth_key"`
		Salt       string            `json:"salt"`
		Locked     map[string]string `json:"locked"` // kid: sealed secret keys
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	old, okOld := b64(req.OldAuthKey, keyLen)
	authKey, okNew := b64(req.AuthKey, keyLen)
	salt, okSalt := b64(req.Salt, saltLen)
	locked, okLocked := map[int64]string{}, true
	for kid, l := range req.Locked {
		id, err := strconv.ParseInt(kid, 10, 64)
		_, ok := b64(l, -1)
		okLocked = okLocked && ok && err == nil
		locked[id] = l
	}
	if !okOld || !okNew || !okSalt || !okLocked {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "auth keys must be 32 bytes, salt 16, locked by kid, all base64")
		return
	}
	u, l, ok := h.proven(w, r, old)
	if !ok {
		return
	}
	ctx := r.Context()
	keys, err := h.st.Keys().List(ctx, s.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// a client that sends nothing would lock the user out of every key
	if n := len(keys); n > 0 && locked[keys[n-1].ID] == "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "locked must have the newest key")
		return
	}

	err = h.st.Tx(ctx, func(tx store.Store) error {
		// another change may have committed since the check
		if cur, err := tx.Users().Login(ctx, u.Email); err != nil || !bytes.Equal(cur.PasswordHash, l.PasswordHash) {
			return errors.Join(errWrongPassword, err)
		}
		if err := tx.Users().SetPassword(ctx, s.WorkspaceID, s.UserID, newCred(salt, authKey)); err != nil {
			return err
		}
		if err := tx.Keys().Relock(ctx, s.UserID, locked); err != nil {
			return err
		}
		return tx.Sessions().DeleteForUser(ctx, s.UserID, s.ID)
	})
	if errors.Is(err, errWrongPassword) {
		httpx.Error(w, http.StatusForbidden, "wrong_password", "the password is wrong")
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	h.hub.Kick(s.UserID, s.ID)
	w.WriteHeader(http.StatusNoContent)
}
