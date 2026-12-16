package user

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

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
	// in a transaction, so an admin removed while this waited makes no invite (see auth.Guard)
	err := h.st.Tx(r.Context(), func(tx store.Store) error {
		return tx.Invites().Create(r.Context(), s.WorkspaceID, hash, req.Role, req.Email, s.UserID, expires)
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	out := map[string]any{"token": token, "role": req.Role, "email": req.Email, "expires_at": expires}
	// an invite without an email has nobody to mail
	if req.Email != nil {
		h.inviteMail(r, s.WorkspaceID, s.UserID, *req.Email, token, expires).addTo(out)
	}
	httpx.JSON(w, http.StatusCreated, out)
}

func (h *Handler) inviteMail(r *http.Request, ws, by int64, to, token string, expires time.Time) linkMail {
	workspace, err := h.st.Workspaces().Get(r.Context(), ws)
	if err != nil {
		return linkMail{Error: err.Error()}
	}
	admin, err := h.st.Users().Get(r.Context(), by)
	if err != nil {
		return linkMail{Error: err.Error()}
	}
	body := admin.DisplayName + " invited you to " + workspace.Name + " on Budgie.\n\n" +
		"Open this link to make your account:\n" + serverURL(r) + "/invite/" + token + "\n\n" +
		"It works once, until " + mailDate(expires) + ".\n"
	return h.mailLink(r, ws, to, "You're invited to Budgie", body)
}

// ListInvites is for admins: the links that still work. Tokens are not kept, so
// they are not here.
func (h *Handler) ListInvites(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	list, err := h.st.Invites().List(r.Context(), s.WorkspaceID, time.Now())
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	out := make([]map[string]any, len(list))
	for i, in := range list {
		out[i] = map[string]any{"id": strconv.FormatInt(in.ID, 10), "role": in.Role, "email": in.Email,
			"created_by": strconv.FormatInt(in.CreatedBy, 10), "expires_at": in.ExpiresAt.UTC()}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"invites": out})
}

// DeleteInvite is for admins; a leaked link stops working.
func (h *Handler) DeleteInvite(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	done(w, r, h.st.Tx(r.Context(), func(tx store.Store) error {
		return tx.Invites().Delete(r.Context(), s.WorkspaceID, id)
	}))
}

var (
	errBadInvite  = errors.New("bad invite")
	errEmailTaken = errors.New("email taken")
	errOtherEmail = errors.New("invite is for another email")
	errNickTaken  = errors.New("nick taken")
)

// nickFree says errNickTaken when someone other than self has the nick,
// deactivated people too. Write transactions run one at a time, so in one this
// check holds until the write; the unique index is only the last guard.
func nickFree(ctx context.Context, tx store.Store, ws int64, nick string, self int64) error {
	id, err := tx.Users().ByNick(ctx, ws, nick)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil
	case err != nil:
		return err
	case id != self:
		return errNickTaken
	}
	return nil
}

func nickTaken(w http.ResponseWriter) {
	httpx.Error(w, http.StatusConflict, "nick_taken", "this username is taken")
}

// AcceptInvite creates the account and logs in. A deactivated account comes back
// with the new name, password and role, but only through an invite made for its email:
// otherwise anyone with a link could take over its private channels and dms. A
// new key pair starts from here; the server opens none of the old ones any more.
func (h *Handler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Nick        string `json:"nick"`
		creds
		Device device `json:"device"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	req.Nick = normNick(req.Nick)
	msg := firstProblem(checkEmail(req.Email), checkName(req.DisplayName), checkNick(req.Nick), req.creds.check(), req.Device.check())
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
		return
	}
	// cheap check first, so a bad link gets its own error before the transaction;
	// Use inside it is still the single-use guard
	ctx := r.Context()
	tokenHash := auth.Hash(r.PathValue("token"))
	ok, err := h.st.Invites().Valid(ctx, tokenHash, time.Now())
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !ok {
		inviteInvalid(w)
		return
	}
	var u User
	var token string
	err = h.st.Tx(ctx, func(tx store.Store) error {
		// a second accept of the same link waits for this transaction, then finds it used
		in, err := tx.Invites().Use(ctx, tokenHash, time.Now())
		if errors.Is(err, store.ErrNotFound) {
			return errBadInvite
		}
		if err != nil {
			return err
		}
		// ASCII case only, the same fold the store's lower() uses: a Unicode fold
		// could pass here and miss the account ByEmail looks for
		if in.Email != nil && asciiLower(*in.Email) != asciiLower(req.Email) {
			return errOtherEmail
		}

		id, deactivated, err := tx.Users().ByEmail(ctx, in.WorkspaceID, req.Email)
		switch {
		// the email goes first: a clash of both says email_taken
		case errors.Is(err, store.ErrNotFound):
			if err = nickFree(ctx, tx, in.WorkspaceID, req.Nick, 0); err == nil {
				u, err = tx.Users().Create(ctx, in.WorkspaceID, req.Email, req.DisplayName, req.Nick, req.cred(), in.Role)
			}
			if err == nil {
				err = tx.Channels().JoinGeneral(ctx, in.WorkspaceID, u.ID)
			}
		case err != nil:
		case !deactivated || in.Email == nil:
			err = errEmailTaken
		default:
			// their own old nick is not a clash
			if err = nickFree(ctx, tx, in.WorkspaceID, req.Nick, id); err == nil {
				u, err = tx.Users().Reactivate(ctx, id, req.DisplayName, req.Nick, req.cred(), in.Role)
			}
		}
		if err == nil {
			err = addKey(ctx, tx, u.ID, req.Key)
		}
		if err != nil {
			return err
		}
		token, err = auth.CreateSession(ctx, tx, u.ID, req.Device.Platform, req.Device.Name)
		return err
	})

	switch {
	case errors.Is(err, errBadInvite):
		inviteInvalid(w)
	case errors.Is(err, errOtherEmail):
		httpx.Error(w, http.StatusForbidden, "invite_email_mismatch", "this invite is for another email")
	case errors.Is(err, errNickTaken):
		nickTaken(w)
	case errors.Is(err, errEmailTaken), errors.Is(err, store.ErrConflict):
		httpx.Error(w, http.StatusConflict, "email_taken", "an account with this email already exists")
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		h.updated(ctx, u.WorkspaceID, u.ID)
		loggedIn(w, r, http.StatusCreated, token, u, req.Device.Platform)
	}
}

func inviteInvalid(w http.ResponseWriter) {
	httpx.Error(w, http.StatusNotFound, "invite_invalid", "this invite link is used, expired or wrong")
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
