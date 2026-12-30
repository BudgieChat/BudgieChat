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
	if err == nil && l.ID != u.ID {
		err = errors.New("the email is another user's too") // another workspace: not this one's password
	}
	if errors.Is(err, store.ErrNotFound) {
		err = httpx.ErrSessionEnded // the account was deleted while the body came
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

// MyKeys is POST /api/me/keys {auth_key}: the user's current key pair, its
// secret keys sealed by the password, {"key": null} for none. A sealed key is
// something to guess the password against offline, so it needs the password,
// not only the session.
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
	key, err := h.st.Keys().Last(r.Context(), u.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpx.Internal(w, r, err)
		return
	}
	// a new password may have committed since the check: its keys must not go
	// to someone who knew only the old one
	if cur, err := h.st.Users().Login(r.Context(), u.Email); err != nil || !bytes.Equal(cur.PasswordHash, l.PasswordHash) {
		httpx.Error(w, http.StatusForbidden, "wrong_password", "the password is wrong")
		return
	}
	out := map[string]any{"key": nil, "has_recovery": false}
	if key.Kid != "" {
		// the app shows a banner until there is a code; the lock itself only the reset link gives
		out["has_recovery"] = key.RecoveryLocked != nil
		key.RecoveryLocked = nil
		out["key"] = key
	}
	httpx.JSON(w, http.StatusOK, out)
}

// SetRecovery is PUT /api/me/recovery {auth_key, kid, recovery_locked}: a new
// recovery code for the current key. The old one stops opening it from the
// server. It needs the password: a stolen session must not put its own code there.
func (h *Handler) SetRecovery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AuthKey        string `json:"auth_key"`
		Kid            string `json:"kid"`
		RecoveryLocked string `json:"recovery_locked"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	authKey, okKey := b64(req.AuthKey, keyLen)
	if _, ok := b64(req.RecoveryLocked, -1); !ok || !okKey {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "auth_key must be 32 bytes and recovery_locked base64")
		return
	}
	u, _, ok := h.proven(w, r, authKey)
	if !ok {
		return
	}
	err := h.st.Tx(r.Context(), func(tx store.Store) error {
		return tx.Keys().SetRecovery(r.Context(), u.ID, req.Kid, req.RecoveryLocked)
	})
	if errors.Is(err, store.ErrConflict) {
		keyChanged(w)
		return
	}
	done(w, r, err)
}

// keyChanged answers a kid that is not the current key any more.
func keyChanged(w http.ResponseWriter) {
	httpx.Error(w, http.StatusConflict, "key_changed", "your key changed; log in again")
}

var errWrongPassword = errors.New("wrong password")

// ChangePassword is POST /api/me/password. The client opened the current key
// with the old password and sends it sealed again with the new one, with its
// kid. Older keys stop opening from the server; devices keep their own copies.
// Messages are not touched. Other sessions end, and a reset link the user had
// stops working.
func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		OldAuthKey string `json:"old_auth_key"`
		AuthKey    string `json:"auth_key"`
		Salt       string `json:"salt"`
		Kid        string `json:"kid"`
		Locked     string `json:"locked"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	old, okOld := b64(req.OldAuthKey, keyLen)
	authKey, okNew := b64(req.AuthKey, keyLen)
	salt, okSalt := b64(req.Salt, saltLen)
	_, okLocked := b64(req.Locked, -1)
	if !okOld || !okNew || !okSalt || !okLocked {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "auth keys must be 32 bytes, salt 16 and locked set, all base64")
		return
	}
	u, l, ok := h.proven(w, r, old)
	if !ok {
		return
	}
	ctx := r.Context()
	err := h.st.Tx(ctx, func(tx store.Store) error {
		// another change may have committed since the check
		if cur, err := tx.Users().Login(ctx, u.Email); err != nil || !bytes.Equal(cur.PasswordHash, l.PasswordHash) {
			return errors.Join(errWrongPassword, err)
		}
		if err := tx.Users().SetPassword(ctx, s.WorkspaceID, s.UserID, newCred(salt, authKey)); err != nil {
			return err
		}
		if err := tx.Keys().Relock(ctx, s.UserID, req.Kid, req.Locked); err != nil {
			return err
		}
		return tx.Sessions().DeleteForUser(ctx, s.UserID, s.ID)
	})
	switch {
	case errors.Is(err, errWrongPassword):
		httpx.Error(w, http.StatusForbidden, "wrong_password", "the password is wrong")
	case errors.Is(err, store.ErrConflict):
		keyChanged(w)
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		h.hub.Kick(s.UserID, s.ID)
		w.WriteHeader(http.StatusNoContent)
	}
}
