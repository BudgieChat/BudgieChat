package user

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/store"
)

// resetTTL is shorter than an invite's: a reset link that leaks from a chat
// takes over the account, and nothing but a new link or its use stops it.
const resetTTL = 3 * 24 * time.Hour

// NewResetLink gives an active user a one time token for POST /api/reset/{token}.
// The link is <server>/reset/<token>; a new one replaces the old. by is the
// admin who makes it, 0 for the server's shell: it stops working if they stop
// being an active admin.
func NewResetLink(ctx context.Context, st store.Store, ws, id, by int64) (string, time.Time, error) {
	token, hash := auth.NewToken()
	expires := time.Now().Add(resetTTL).UTC().Truncate(time.Second)
	return token, expires, st.Users().SetReset(ctx, ws, id, hash, expires, by)
}

// CreateResetLink is for admins. Only the person who opens the link knows the
// new password, so an admin never holds a password that opens someone's keys.
func (h *Handler) CreateResetLink(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var token string
	var expires time.Time
	// in a transaction, so an admin removed meanwhile makes no link
	err := h.st.Tx(r.Context(), func(tx store.Store) (err error) {
		token, expires, err = NewResetLink(r.Context(), tx, s.WorkspaceID, id, s.UserID)
		return err
	})
	if err != nil {
		done(w, r, err)
		return
	}
	out := map[string]any{"token": token, "expires_at": expires}
	h.resetMail(r, s.WorkspaceID, id, token, expires).addTo(out)
	httpx.JSON(w, http.StatusCreated, out)
}

// resetMail sends the link to the account's own email, never to anyone else.
func (h *Handler) resetMail(r *http.Request, ws, id int64, token string, expires time.Time) linkMail {
	u, err := h.st.Users().Get(r.Context(), id)
	if err != nil {
		return linkMail{Error: err.Error()}
	}
	workspace, err := h.st.Workspaces().Get(r.Context(), ws)
	if err != nil {
		return linkMail{Error: err.Error()}
	}
	body := "An admin of " + workspace.Name + " made you a link to set a new Budgie password:\n" +
		serverURL(r) + "/reset/" + token + "\n\n" +
		"It works once, until " + mailDate(expires) + ". To keep your encrypted messages, paste the link " +
		"into the Budgie app and enter your recovery code there.\n\n" +
		"If you didn't ask for it, tell your admin.\n"
	return h.mailLink(r, ws, u.Email, "Set a new Budgie password", body)
}

// ResetKey is GET /api/reset/{token}: the user's current key with its
// recovery lock, so the app can open it with the recovery code before it
// sets a new password. It does not use the link. {"key": null} for no key.
func (h *Handler) ResetKey(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := h.st.Users().ResetUser(ctx, auth.Hash(r.PathValue("token")), time.Now())
	if err != nil {
		resetInvalid(w, r, err)
		return
	}
	key, err := h.st.Keys().Last(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		httpx.JSON(w, http.StatusOK, map[string]any{"key": nil})
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	key.Locked = nil
	httpx.JSON(w, http.StatusOK, map[string]any{"key": key})
}

// Reset sets a new password with a reset link and logs in; every other session
// ends. Two ways: with key, a new key pair and recovery code start, and the
// old keys stop opening from the server; with kid and locked, the app opened
// the current key with the recovery code and seals it again with the new
// password, so nothing is lost.
func (h *Handler) Reset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		creds
		Kid    string `json:"kid"`
		Locked string `json:"locked"`
		Device device `json:"device"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	keep := req.Key == (newKey{})
	msg := req.creds.check()
	if keep {
		_, a := b64(req.AuthKey, keyLen)
		_, s := b64(req.Salt, saltLen)
		_, l := b64(req.Locked, -1)
		msg = ""
		if !a || !s || !l {
			msg = "auth_key must be 32 bytes, salt 16 and locked set, all base64"
		}
	}
	if msg = firstProblem(msg, req.Device.check()); msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
		return
	}
	// a read first: a wrong link must not take the only writer for nothing.
	// UseReset inside the transaction is still the single-use guard
	ctx := r.Context()
	tokenHash := auth.Hash(r.PathValue("token"))
	if _, err := h.st.Users().ResetUser(ctx, tokenHash, time.Now()); err != nil {
		resetInvalid(w, r, err)
		return
	}
	var u User
	var token string
	err := h.st.Tx(ctx, func(tx store.Store) error {
		id, ws, err := tx.Users().UseReset(ctx, tokenHash, time.Now())
		if err != nil {
			return err
		}
		if err := tx.Users().SetPassword(ctx, ws, id, req.cred()); err != nil {
			return err
		}
		if keep {
			err = tx.Keys().Relock(ctx, id, req.Kid, req.Locked)
		} else {
			err = addKey(ctx, tx, id, req.Key)
		}
		if err != nil {
			return err
		}
		if err := tx.Sessions().DeleteForUser(ctx, id, 0); err != nil {
			return err
		}
		if token, err = auth.CreateSession(ctx, tx, id, req.Device.Platform, req.Device.Name); err != nil {
			return err
		}
		u, err = tx.Users().Get(ctx, id)
		return err
	})
	if errors.Is(err, store.ErrConflict) {
		keyChanged(w)
		return
	}
	if err != nil {
		resetInvalid(w, r, err)
		return
	}
	// the new session has no socket yet
	h.hub.Kick(u.ID, 0)
	// a new key goes to everyone: their clients seal messages to it from now on
	if !keep {
		h.updated(ctx, u.WorkspaceID, u.ID)
	}
	loggedIn(w, r, http.StatusOK, token, u, req.Device.Platform)
}

// resetInvalid writes a used, expired or wrong link as 404, other errors as 500.
func resetInvalid(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil || errors.Is(err, store.ErrNotFound) {
		httpx.Error(w, http.StatusNotFound, "reset_invalid", "this reset link is used, expired or wrong")
		return
	}
	httpx.Internal(w, r, err)
}
