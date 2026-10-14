package user

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/store"
)

const inviteTTL = 7 * 24 * time.Hour

// CreateInvite is for admins. The link is <server>/invite/<token>; one person can use it once.
// With an email, only that email can use it.
func (h *Handler) CreateInvite(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		Role  string  `json:"role"`
		Email *string `json:"email"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if req.Role == "" {
		req.Role = "member"
	}
	if req.Role != "member" && req.Role != "admin" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "role must be member or admin")
		return
	}
	if req.Email != nil {
		*req.Email = strings.TrimSpace(*req.Email)
		if msg := checkEmail(*req.Email); msg != "" {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
			return
		}
	}
	token, hash := auth.NewToken()
	expires := time.Now().Add(inviteTTL).UTC().Truncate(time.Second)
	if err := h.st.Invites().Create(r.Context(), s.WorkspaceID, hash, req.Role, req.Email, s.UserID, expires); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"token": token, "role": req.Role, "email": req.Email, "expires_at": expires})
}

var (
	errBadInvite  = errors.New("bad invite")
	errEmailTaken = errors.New("email taken")
	errOtherEmail = errors.New("invite is for another email")
)

// AcceptInvite creates the account and logs in. A deactivated account comes back
// with the new name, password and role, but only through an invite made for its email:
// otherwise anyone with a link could take over its private channels and dms.
func (h *Handler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		Device      device `json:"device"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	msg := firstProblem(checkEmail(req.Email), checkName(req.DisplayName), checkPassword(req.Password), req.Device.check())
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}

	ctx := r.Context()
	var u User
	var token string
	err = h.st.Tx(ctx, func(tx store.Store) error {
		// a second accept of the same link waits for this transaction, then finds it used
		in, err := tx.Invites().Use(ctx, auth.Hash(r.PathValue("token")), time.Now())
		if errors.Is(err, store.ErrNotFound) {
			return errBadInvite
		}
		if err != nil {
			return err
		}
		if in.Email != nil && !strings.EqualFold(*in.Email, req.Email) {
			return errOtherEmail
		}

		id, deactivated, err := tx.Users().ByEmail(ctx, in.WorkspaceID, req.Email)
		switch {
		case errors.Is(err, store.ErrNotFound):
			u, err = tx.Users().Create(ctx, in.WorkspaceID, req.Email, req.DisplayName, string(hash), in.Role)
			if err == nil {
				err = tx.Channels().JoinGeneral(ctx, in.WorkspaceID, u.ID)
			}
		case err != nil:
		case !deactivated || in.Email == nil:
			err = errEmailTaken
		default:
			u, err = tx.Users().Reactivate(ctx, id, req.DisplayName, string(hash), in.Role)
		}
		if err != nil {
			return err
		}
		token, err = auth.CreateSession(ctx, tx, u.ID, req.Device.Platform, req.Device.Name)
		return err
	})

	switch {
	case errors.Is(err, errBadInvite):
		httpx.Error(w, http.StatusNotFound, "invite_invalid", "this invite link is used, expired or wrong")
	case errors.Is(err, errOtherEmail):
		httpx.Error(w, http.StatusForbidden, "invite_email_mismatch", "this invite is for another email")
	case errors.Is(err, errEmailTaken), errors.Is(err, store.ErrConflict):
		httpx.Error(w, http.StatusConflict, "email_taken", "an account with this email already exists")
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		h.updated(ctx, u.WorkspaceID, u.ID)
		loggedIn(w, r, http.StatusCreated, token, u, req.Device.Platform)
	}
}
