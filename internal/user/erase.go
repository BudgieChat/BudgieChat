package user

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

var (
	errOtherUser   = errors.New("the email is not this user's")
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

// DeleteMe is DELETE /api/me {"auth_key": "..."}. The session alone is not
// enough: a stolen one must not delete the account. The account is always the
// session's; a body that names another one is refused.
func (h *Handler) DeleteMe(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		AuthKey string    `json:"auth_key"`
		ID      *httpx.ID `json:"id"`
		UserID  *httpx.ID `json:"user_id"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if req.ID != nil || req.UserID != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "this deletes your own account, send no id")
		return
	}
	h.erase(w, r, req.AuthKey, s.UserID, nil)
}

// DeleteUser is DELETE /api/users/{id} {"auth_key": "...", "email": "..."} for
// admins: their own password, and the email of the person, so a click on the
// wrong row deletes nobody.
func (h *Handler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		AuthKey string `json:"auth_key"`
		Email   string `json:"email"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if id == auth.FromContext(r.Context()).UserID {
		httpx.Error(w, http.StatusBadRequest, "cannot_delete_self", "delete your own account in your profile")
		return
	}
	email := strings.TrimSpace(req.Email)
	h.erase(w, r, req.AuthKey, id, &email)
}

// erase closes the account and leaves its messages and files to the background
// job, so the answer does not wait for them. email is what an admin typed, nil
// for the user's own account.
func (h *Handler) erase(w http.ResponseWriter, r *http.Request, authKey string, id int64, email *string) {
	s := auth.FromContext(r.Context())
	ctx := r.Context()
	u, l, ok := h.authKey(w, r, authKey)
	if !ok {
		return
	}
	// counted before the transaction: nobody's write waits for it
	f, err := h.st.Privacy().Footprint(ctx, s.WorkspaceID, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	var e model.Erasure
	var created bool
	err = h.st.Tx(ctx, func(tx store.Store) error {
		if err := stillProven(ctx, tx, u, l); err != nil {
			return err
		}
		target, err := h.deletable(ctx, tx, s.WorkspaceID, id)
		if err != nil {
			return err
		}
		// a second request finds the account deleted and gets the job of the first
		if email != nil && !target.Deleted && asciiLower(*email) != asciiLower(target.Email) {
			return errOtherUser
		}
		e, created, err = tx.Privacy().CloseAccount(ctx, s.WorkspaceID, id, email == nil, f.Messages, time.Now())
		return err
	})
	if err != nil {
		eraseFailed(w, r, err)
		return
	}
	if created {
		h.hub.Kick(id, 0)
		h.updated(context.WithoutCancel(ctx), s.WorkspaceID, id)
		h.Wake()
	}
	if email == nil {
		auth.ClearCookie(w)
		w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	}
	httpx.JSON(w, http.StatusAccepted, map[string]any{"erasure": e})
}

func eraseFailed(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errWrongPassword):
		httpx.Error(w, http.StatusForbidden, "wrong_password", "the password is wrong")
	case errors.Is(err, errOtherUser):
		httpx.Error(w, http.StatusBadRequest, "email_mismatch", "this is not the email of that person")
	case errors.Is(err, errNoDeleteBot):
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "a bot has no account to delete")
	case errors.Is(err, store.ErrLastAdmin):
		httpx.Error(w, http.StatusConflict, "last_admin", "the only admin cannot be deleted, invite another admin first")
	case errors.Is(err, errNotFound):
		httpx.NotFound(w)
	default:
		httpx.Internal(w, r, err)
	}
}

// Erasures is GET /api/admin/erasures: every deletion, running and done.
func (h *Handler) Erasures(w http.ResponseWriter, r *http.Request) {
	list, err := h.st.Privacy().Erasures(r.Context(), auth.FromContext(r.Context()).WorkspaceID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if list == nil {
		list = []model.Erasure{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"erasures": list})
}

// RetryErasure is POST /api/admin/erasures/{id}/retry: try a stuck one now.
func (h *Handler) RetryErasure(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	err := h.st.Tx(r.Context(), func(tx store.Store) error {
		return tx.Privacy().RetryErasure(r.Context(), s.WorkspaceID, id, time.Now())
	})
	if err == nil {
		h.Wake()
	}
	done(w, r, err)
}
