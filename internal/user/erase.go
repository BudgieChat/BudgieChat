package user

import (
	"bytes"
	"context"
	"errors"
	"net/http"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

var (
	errNoDeleteBot = errors.New("a bot has no account")
)

// authKey reads the auth_key of a body and proves it. The answer is written
// when it is missing or wrong.
func (h *Handler) authKey(w http.ResponseWriter, r *http.Request, s string) (User, model.Login, bool) {
	key, ok := b64(s, keyLen)
	if !ok {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "auth_key must be 32 bytes, base64")
		return User{}, model.Login{}, false
	}
	return h.proven(w, r, key)
}

// stillProven says errWrongPassword when the password changed since proven. Run
// it in the write transaction.
func stillProven(ctx context.Context, tx store.Store, u User, l model.Login) error {
	cur, err := tx.Users().Login(ctx, u.Email)
	if err != nil {
		return err
	}
	if !bytes.Equal(cur.PasswordHash, l.PasswordHash) {
		return errWrongPassword
	}
	return nil
}

// Verify is POST /api/me/verify {"auth_key": "...", "user_id": "8"}: the first
// screen of a deletion. It checks the password and says what would be deleted;
// user_id is for admins, without it the account is the caller's own. It changes
// nothing, and the deletion checks everything again.
func (h *Handler) Verify(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		AuthKey string    `json:"auth_key"`
		UserID  *httpx.ID `json:"user_id"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	id := s.UserID
	if req.UserID != nil && int64(*req.UserID) != id {
		if s.Role != "admin" {
			httpx.Error(w, http.StatusForbidden, "forbidden", "only admins can do this")
			return
		}
		id = int64(*req.UserID)
	}
	if _, _, ok := h.authKey(w, r, req.AuthKey); !ok {
		return
	}
	ctx := r.Context()
	if _, err := h.deletable(ctx, h.st, s.WorkspaceID, id); err != nil {
		eraseFailed(w, r, err)
		return
	}
	f, err := h.st.Privacy().Footprint(ctx, s.WorkspaceID, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	others, err := h.st.Reports().Admins(ctx, s.WorkspaceID, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, struct {
		model.Footprint
		// OnlyAdmin: the account cannot be deleted before someone else is an admin
		OnlyAdmin bool `json:"only_admin"`
	}{f, len(others) == 0})
}

// deletable is the user, or store.ErrNotFound for another workspace and errNoDeleteBot for a bot.
func (h *Handler) deletable(ctx context.Context, st store.Store, ws, id int64) (User, error) {
	u, err := st.Users().Get(ctx, id)
	if err == nil && u.WorkspaceID != ws {
		err = store.ErrNotFound
	}
	if err == nil && u.Bot {
		err = errNoDeleteBot
	}
	return u, err
}

func eraseFailed(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errWrongPassword):
		httpx.Error(w, http.StatusForbidden, "wrong_password", "the password is wrong")
	case errors.Is(err, errNoDeleteBot):
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "a bot has no account to delete")
	case errors.Is(err, errNotFound):
		httpx.NotFound(w)
	default:
		httpx.Internal(w, r, err)
	}
}
