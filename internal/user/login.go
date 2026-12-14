package user

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/store"
)

var errSetUp = errors.New("already set up")

// NewSetupCode is the code for POST /api/setup: 60 random bits, A-Z and 2-7.
func NewSetupCode() string { return rand.Text()[:12] }

// loginDelay slows every attempt on an email that is over its limit
const loginDelay = 2 * time.Second

// Setup creates the workspace and its first admin. It works only once.
func (h *Handler) Setup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkspaceName string `json:"workspace_name"`
		Email         string `json:"email"`
		DisplayName   string `json:"display_name"`
		Nick          string `json:"nick"`
		creds
		Device    device `json:"device"`
		SetupCode string `json:"setup_code"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	req.WorkspaceName = strings.TrimSpace(req.WorkspaceName)
	req.Email = strings.TrimSpace(req.Email)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	req.Nick = normNick(req.Nick)
	msg := firstProblem(checkName(req.WorkspaceName), checkEmail(req.Email), checkName(req.DisplayName), checkNick(req.Nick),
		req.creds.check(), req.Device.check())
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
		return
	}

	ctx := r.Context()
	if err := notSetUp(ctx, h.st); err != nil {
		setupFailed(w, r, err)
		return
	}
	// the code is in the server log: the first one to reach a new server is not
	// the admin unless they can read it
	code := []byte(strings.ToUpper(strings.TrimSpace(req.SetupCode)))
	if h.setup == "" || subtle.ConstantTimeCompare(code, []byte(h.setup)) != 1 {
		httpx.Error(w, http.StatusForbidden, "bad_setup_code", "the setup code is wrong; the server writes it to its log")
		return
	}
	var u User
	var token string
	err := h.st.Tx(ctx, func(tx store.Store) error {
		// write transactions run one at a time: a second setup waits, then sees the workspace
		if err := notSetUp(ctx, tx); err != nil {
			return err
		}
		ws, err := tx.Workspaces().Create(ctx, req.WorkspaceName)
		if err != nil {
			return err
		}
		if u, err = tx.Users().Create(ctx, ws, req.Email, req.DisplayName, req.Nick, req.cred(), "admin"); err != nil {
			return err
		}
		if err := addKey(ctx, tx, u.ID, req.Key); err != nil {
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

// SetupNeeded is GET /api/setup: {"needed": true} while the server has no
// workspace, so the login page offers setup only then. POST /api/setup says
// the same with a 409, so this tells nobody anything new.
func (h *Handler) SetupNeeded(w http.ResponseWriter, r *http.Request) {
	err := notSetUp(r.Context(), h.st)
	if err != nil && !errors.Is(err, errSetUp) {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"needed": err == nil})
}

func setupFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errSetUp) {
		httpx.Error(w, http.StatusConflict, "already_set_up", "this server is already set up")
		return
	}
	httpx.Internal(w, r, err)
}

// addKey stores the key pair of a new password; it becomes the current one.
func addKey(ctx context.Context, tx store.Store, userID int64, k newKey) error {
	return tx.Keys().Add(ctx, userID, k.Box, k.Sign, k.Locked, k.RecoveryLocked)
}

// Prelogin gives the salt and kdf a client needs to turn the password into
// auth_key. An email without a password gets a made up salt, the same every
// time, so the answer does not tell which emails have an account. Every email
// runs the same queries, so neither does the time it takes.
func (h *Handler) Prelogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	typed := strings.TrimSpace(req.Email)
	if len(typed) > 254 {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "email is not valid")
		return
	}
	ctx := r.Context()
	l, err := h.st.Users().Login(ctx, typed)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpx.Internal(w, r, err)
		return
	}
	// the first workspace's secret, for every email
	var secret string
	ids, err := h.st.Workspaces().IDs(ctx)
	if err == nil && len(ids) > 0 {
		wsp, e := h.st.Workspaces().Get(ctx, ids[0])
		secret, err = wsp.Secret, e
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	fake := fakeSalt(secret, typed)
	salt, ok := credSalt(string(l.PasswordHash))
	if !ok {
		salt = fake
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"salt": base64.StdEncoding.EncodeToString(salt), "kdf": kdf})
}

// hiddenIP warns once about a proxy that hides the client
var hiddenIP sync.Once

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email   string `json:"email"`
		AuthKey string `json:"auth_key"`
		Device  device `json:"device"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if msg := req.Device.check(); msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
		return
	}
	authKey, ok := b64(req.AuthKey, keyLen)
	if !ok {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "auth_key must be 32 bytes, base64")
		return
	}

	// ponytail: login does not ask for a workspace while there is one per server; hosted adds a slug
	ctx := r.Context()
	// the store folds ASCII case only, so it gets the email as typed
	typed := strings.TrimSpace(req.Email)
	if len(typed) > 254 {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "email is not valid")
		return
	}
	// the limiter keeps a hash, so a long email does not sit in memory for 15 minutes
	sum := sha256.Sum256([]byte(strings.ToLower(typed)))
	email := string(sum[:])
	l, err := h.st.Users().Login(ctx, typed)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpx.Internal(w, r, err)
		return
	}
	id, ws, hash := l.ID, l.WorkspaceID, l.PasswordHash
	// an unknown email gets the same limit as a real one, so the 429 does not
	// tell which emails have an account; every email runs this query, so the
	// time does not tell either
	ids, err := h.st.Workspaces().IDs(ctx)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if id == 0 && len(ids) > 0 {
		ws = ids[0]
	}

	// three counts: per ip and email, which blocks, but only when the ip is really
	// the client's; per ip alone with a higher limit, so new emails do not start
	// from zero; and per email alone, which slows the attempt down whatever the
	// headers say. So a hidden ip never locks the account and a spoofed one never
	// skips the limit.
	ip, known := httpx.ClientIP(r)
	if !known {
		hiddenIP.Do(func() {
			slog.Warn("a trusted proxy sends no X-Forwarded-For or X-Real-IP: failed logins only slow down, they do not block")
		})
	}
	ipKey, emailKey, netKey := ip+"|"+email, "|"+email, httpx.Network(ip)+"|"
	max := settings.Get[int](h.settings, ws, "auth.login_attempts_per_15m")
	now := time.Now()
	// each attempt counts before it is checked, so a burst of them cannot all
	// pass; a right one takes its count back below
	if known {
		if !h.limiter.take(ipKey, max, now) {
			httpx.Error(w, http.StatusTooManyRequests, "too_many_attempts", "too many failed logins, try again later")
			return
		}
		if !h.limiter.take(netKey, max*ipLimitFactor, now) {
			h.limiter.refund(ipKey, now)
			httpx.Error(w, http.StatusTooManyRequests, "too_many_attempts", "too many failed logins, try again later")
			return
		}
	}
	if counted := h.limiter.take(emailKey, max, now); !counted {
		// ponytail: parallel attempts each sleep on their own; the client's argon2id run is the real floor
		select {
		case <-time.After(loginDelay):
		case <-ctx.Done():
			return
		}
	} else if id != 0 && credMatches(string(hash), authKey) && !l.Deactivated {
		// the email count keeps only wrong guesses
		defer h.limiter.refund(emailKey, now)
	}
	if id == 0 || !credMatches(string(hash), authKey) {
		httpx.Error(w, http.StatusUnauthorized, "invalid_login", "wrong email or password")
		return
	}
	if l.Deactivated {
		// no refund: guesses at a deactivated account keep counting
		httpx.Error(w, http.StatusForbidden, "deactivated", "this account is deactivated")
		return
	}
	if known {
		h.limiter.reset(ipKey)
		h.limiter.refund(netKey, now)
	}

	var token string
	err = h.st.Tx(ctx, func(tx store.Store) error {
		// no session when a reset or deactivation committed meanwhile
		cur, err := tx.Users().Login(ctx, typed)
		if err == nil && (cur.ID != id || cur.Deactivated || !bytes.Equal(cur.PasswordHash, hash)) {
			err = store.ErrNotFound
		}
		if err != nil {
			return err
		}
		token, err = auth.CreateSession(ctx, tx, id, req.Device.Platform, req.Device.Name)
		return err
	})
	if errors.Is(err, store.ErrNotFound) {
		httpx.Error(w, http.StatusUnauthorized, "invalid_login", "wrong email or password")
		return
	}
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
