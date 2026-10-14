package user

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/store"
)

// dummyHash keeps a login with an unknown email as slow as a wrong password.
var dummyHash = sync.OnceValue(func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("not a real password"), bcrypt.DefaultCost)
	return h
})

var errSetUp = errors.New("already set up")

// Setup creates the workspace and its first admin. It works only once.
func (h *Handler) Setup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkspaceName string `json:"workspace_name"`
		Email         string `json:"email"`
		DisplayName   string `json:"display_name"`
		Password      string `json:"password"`
		Device        device `json:"device"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	req.WorkspaceName = strings.TrimSpace(req.WorkspaceName)
	req.Email = strings.TrimSpace(req.Email)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	msg := firstProblem(checkName(req.WorkspaceName), checkEmail(req.Email), checkName(req.DisplayName),
		checkPassword(req.Password), req.Device.check())
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
		return
	}

	// cheap check first, so a set up server does not hash passwords for anyone
	ctx := r.Context()
	if err := notSetUp(ctx, h.st); err != nil {
		setupFailed(w, r, err)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}

	var u User
	var token string
	err = h.st.Tx(ctx, func(tx store.Store) error {
		// write transactions run one at a time: a second setup waits, then sees the workspace
		if err := notSetUp(ctx, tx); err != nil {
			return err
		}
		ws, err := tx.Workspaces().Create(ctx, req.WorkspaceName)
		if err != nil {
			return err
		}
		if u, err = tx.Users().Create(ctx, ws, req.Email, req.DisplayName, string(hash), "admin"); err != nil {
			return err
		}
		if err := tx.Channels().CreateGeneral(ctx, ws, u.ID); err != nil {
			return err
		}
		token, err = auth.CreateSession(ctx, tx, u.ID, req.Device.Platform, req.Device.Name)
		return err
	})
	if err != nil {
		setupFailed(w, r, err)
		return
	}
	loggedIn(w, r, http.StatusCreated, token, u, req.Device.Platform)
}

// notSetUp returns errSetUp once the server has a workspace.
func notSetUp(ctx context.Context, st store.Store) error {
	done, err := st.Workspaces().Any(ctx)
	if err == nil && done {
		err = errSetUp
	}
	return err
}

func setupFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errSetUp) {
		httpx.Error(w, http.StatusConflict, "already_set_up", "this server is already set up")
		return
	}
	httpx.Internal(w, r, err)
}

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Device   device `json:"device"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if msg := req.Device.check(); msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
		return
	}

	// ponytail: login does not ask for a workspace while there is one per server; hosted adds a slug
	ctx := r.Context()
	// the store folds ASCII case only, so it gets the email as typed
	typed := strings.TrimSpace(req.Email)
	email := strings.ToLower(typed)
	l, err := h.st.Users().Login(ctx, typed)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpx.Internal(w, r, err)
		return
	}
	id, ws, hash := l.ID, l.WorkspaceID, l.PasswordHash

	// ponytail: RemoteAddr only; behind a proxy every client shares one ip, so the key still has the email
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	key := ip + "|" + email
	now := time.Now()
	if h.limiter.blocked(key, settings.Get[int](h.settings, ws, "auth.login_attempts_per_15m"), now) {
		httpx.Error(w, http.StatusTooManyRequests, "too_many_attempts", "too many failed logins, try again later")
		return
	}
	if id == 0 {
		hash = dummyHash()
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(req.Password)) != nil || id == 0 {
		h.limiter.fail(key, now)
		httpx.Error(w, http.StatusUnauthorized, "invalid_login", "wrong email or password")
		return
	}
	h.limiter.reset(key)
	if l.Deactivated {
		httpx.Error(w, http.StatusForbidden, "deactivated", "this account is deactivated")
		return
	}

	token, err := auth.CreateSession(ctx, h.st, id, req.Device.Platform, req.Device.Name)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	u, err := h.st.Users().Get(ctx, id)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	loggedIn(w, r, http.StatusOK, token, u, req.Device.Platform)
}

// loggedIn gives the web client a cookie and the apps a token.
func loggedIn(w http.ResponseWriter, r *http.Request, status int, token string, u User, platform string) {
	resp := map[string]any{"user": u}
	if platform == "web" {
		auth.SetCookie(w, r, token)
	} else {
		resp["token"] = token
	}
	httpx.JSON(w, status, resp)
}
