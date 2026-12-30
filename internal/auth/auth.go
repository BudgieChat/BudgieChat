// Package auth handles sessions: opaque tokens, the middleware and logout.
// Feature packages import it to read the current session.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

const cookieName = "budgie_session"

// Session is the logged in device of a request.
type Session = model.Session

type ctxKey struct{}

// hashKey keeps the token hash next to the session, for Guard.
type hashKey struct{}

// FromContext returns the session that Require put in the context.
func FromContext(ctx context.Context) Session {
	s, _ := ctx.Value(ctxKey{}).(Session)
	return s
}

// Detached is ctx without its session and without its end: for what the server
// writes itself after a request is done.
func Detached(ctx context.Context) context.Context {
	ctx = context.WithValue(context.WithoutCancel(ctx), ctxKey{}, Session{})
	return context.WithValue(ctx, hashKey{}, []byte(nil))
}

// Guard wraps st so each write transaction of a logged in request looks at its
// session again: Require looked before the body came, and a logout, reset or
// deactivation may have committed since. Writes run one at a time, so nothing
// commits between this check and the write.
func Guard(st store.Store) store.Store { return guard{st} }

type guard struct{ store.Store }

func (g guard) Tx(ctx context.Context, f func(store.Store) error) error {
	hash, _ := ctx.Value(hashKey{}).([]byte)
	if hash == nil {
		return g.Store.Tx(ctx, f)
	}
	want := FromContext(ctx)
	return g.Store.Tx(ctx, func(tx store.Store) error {
		s, _, err := tx.Sessions().Lookup(ctx, hash)
		if errors.Is(err, store.ErrNotFound) || err == nil && s.Role != want.Role {
			return httpx.ErrSessionEnded
		}
		if err != nil {
			return err
		}
		return f(tx)
	})
}

type Auth struct {
	st       store.Store
	idleDays func(ws int64) int // auth.session_idle_days; a func so auth does not import settings
	every    time.Duration      // how often Run writes last_seen_at
	mu       sync.Mutex
	seen     map[int64]struct{} // session ids to write to last_seen_at
}

func New(st store.Store, idleDays func(ws int64) int) *Auth {
	return &Auth{st: st, idleDays: idleDays, seen: map[int64]struct{}{}, every: time.Minute}
}

// NewToken returns a random token and the hash to store for it.
func NewToken() (token string, hash []byte) {
	b := make([]byte, 32)
	rand.Read(b)
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, Hash(token)
}

func Hash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// CreateSession stores a new session and returns its token. Only the hash is stored.
func CreateSession(ctx context.Context, st store.Store, userID int64, platform, device string) (string, error) {
	token, hash := NewToken()
	return token, st.Sessions().Create(ctx, userID, hash, platform, device)
}

// SetCookie is for the web client; apps send the token in the Authorization header.
func SetCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   400 * 24 * 3600, // browsers cap it here; idle sessions end on the server
		HttpOnly: true,
		Secure:   httpx.HTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func tokenFrom(r *http.Request) string {
	// the scheme is case insensitive (RFC 7235)
	if h := r.Header.Get("Authorization"); len(h) >= 7 && strings.EqualFold(h[:7], "Bearer ") {
		return h[7:]
	}
	if c, err := r.Cookie(cookieName); err == nil {
		return c.Value
	}
	return ""
}

var errNoSession = errors.New("no session")

// Require lets the request in only with a live session.
func (a *Auth) Require(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := tokenFrom(r)
		s, err := a.lookup(r.Context(), token)
		if errors.Is(err, errNoSession) {
			httpx.Error(w, http.StatusUnauthorized, "unauthorized", "log in first")
			return
		}
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		ctx := context.WithValue(r.Context(), ctxKey{}, s)
		next(w, r.WithContext(context.WithValue(ctx, hashKey{}, Hash(token))))
	})
}

// Check says if the request's session still works, like Require would.
func (a *Auth) Check(r *http.Request) bool {
	_, err := a.lookup(r.Context(), tokenFrom(r))
	return err == nil
}

// RequireAdmin is Require plus the admin role.
func (a *Auth) RequireAdmin(next http.HandlerFunc) http.Handler {
	return a.Require(func(w http.ResponseWriter, r *http.Request) {
		if FromContext(r.Context()).Role != "admin" {
			httpx.Error(w, http.StatusForbidden, "forbidden", "only admins can do this")
			return
		}
		next(w, r)
	})
}

// ponytail: one indexed query per request, cache sessions in memory if it shows up in profiles
func (a *Auth) lookup(ctx context.Context, token string) (Session, error) {
	var s Session
	if token == "" {
		return s, errNoSession
	}
	s, lastSeen, err := a.st.Sessions().Lookup(ctx, Hash(token))
	if errors.Is(err, store.ErrNotFound) {
		return s, errNoSession
	}
	if err != nil {
		return s, err
	}
	if time.Since(lastSeen) > time.Duration(a.idleDays(s.WorkspaceID))*24*time.Hour {
		if err := a.st.Sessions().Delete(ctx, s.ID); err != nil {
			return s, err
		}
		return s, errNoSession
	}
	a.Seen(s.ID)
	return s, nil
}

// Seen marks a session as used now; last_seen_at is written with the next batch.
func (a *Auth) Seen(sessionID int64) {
	a.mu.Lock()
	a.seen[sessionID] = struct{}{}
	a.mu.Unlock()
}

func ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1})
}

// Run writes last_seen_at every minute and drops idle sessions every hour, until ctx ends.
func (a *Auth) Run(ctx context.Context) {
	tick := time.NewTicker(a.every)
	defer tick.Stop()
	for n := 0; ; n++ {
		if n%60 == 0 {
			if err := a.dropIdle(ctx); err != nil {
				slog.Warn("dropping idle sessions failed", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if err := a.flushSeen(ctx); err != nil {
			slog.Warn("writing last_seen_at failed", "err", err)
		}
	}
}

func (a *Auth) flushSeen(ctx context.Context) error {
	a.mu.Lock()
	ids := slices.Collect(maps.Keys(a.seen))
	a.seen = map[int64]struct{}{}
	a.mu.Unlock()
	if len(ids) == 0 {
		return nil
	}
	return a.st.Sessions().Touch(ctx, ids, time.Now())
}

// dropIdle deletes sessions that were not used for auth.session_idle_days.
func (a *Auth) dropIdle(ctx context.Context) error {
	workspaces, err := a.st.Workspaces().IDs(ctx)
	if err != nil {
		return err
	}
	for _, ws := range workspaces {
		before := time.Now().Add(-time.Duration(a.idleDays(ws)) * 24 * time.Hour)
		if err := a.st.Sessions().DropIdle(ctx, ws, before); err != nil {
			return err
		}
	}
	return nil
}
