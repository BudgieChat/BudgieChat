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
	httpx.JSON(w, http.StatusCreated, map[string]any{"token": token, "expires_at": expires})
}

// Reset sets a new password with a reset link and logs in; every other session
// ends. Keys sealed with the old password cannot be opened now, so they lose
// locked and a new key pair starts.
func (h *Handler) Reset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		creds
		Device device `json:"device"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if msg := firstProblem(req.creds.check(), req.Device.check()); msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
		return
	}
	// a read first: a wrong link must not take the only writer for nothing.
	// UseReset inside the transaction is still the single-use guard
	ctx := r.Context()
	tokenHash := auth.Hash(r.PathValue("token"))
	if ok, err := h.st.Users().ResetValid(ctx, tokenHash, time.Now()); err != nil || !ok {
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
		if err := tx.Keys().Relock(ctx, id, nil); err != nil {
			return err
		}
		if err := addKey(ctx, tx, id, req.Key); err != nil {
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
	if err != nil {
		resetInvalid(w, r, err)
		return
	}
	// the new session has no socket yet
	h.hub.Kick(u.ID, 0)
	// the new key goes to everyone: their clients seal messages to it from now on
	h.updated(ctx, u.WorkspaceID, u.ID)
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
