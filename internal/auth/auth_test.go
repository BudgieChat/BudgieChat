package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/internal/testdb"
)

func newAuth(t *testing.T) (*Auth, *sqlite.Store, int64, int64) {
	t.Helper()
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	return New(db, func(int64) int { return 90 }), db, ws, user
}

// get calls a protected handler and returns the status.
func get(a *Auth, token string) int {
	h := a.Require(func(w http.ResponseWriter, r *http.Request) {
		if FromContext(r.Context()).ID == 0 {
			w.WriteHeader(500)
		}
	})
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

func TestTokenFrom(t *testing.T) {
	for header, want := range map[string]string{
		"Bearer abc": "abc", "bearer abc": "abc", "BEARER abc": "abc",
		"Basic abc": "", "Bearerabc": "", "Bearer": "", "": "",
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Authorization", header)
		if got := tokenFrom(r); got != want {
			t.Errorf("%q: %q, want %q", header, got, want)
		}
	}
}

func lastSeen(t *testing.T, db *sqlite.Store, token string) time.Time {
	t.Helper()
	var ts time.Time
	if err := db.DB().QueryRow("SELECT last_seen_at FROM sessions WHERE token_hash = ?", Hash(token)).Scan(&ts); err != nil {
		t.Fatal(err)
	}
	return ts
}

func TestRequireAndLastSeen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, db, _, user := newAuth(t)
	token, err := CreateSession(ctx, db, user, "ios", "phone")
	if err != nil {
		t.Fatal(err)
	}
	if code := get(a, "wrong"); code != 401 {
		t.Fatalf("wrong token: %d", code)
	}

	// last_seen_at is written later in one batch, not on every request
	db.DB().Exec("UPDATE sessions SET last_seen_at = ?", time.Now().Add(-24*time.Hour))
	if code := get(a, token); code != 200 {
		t.Fatalf("good token: %d", code)
	}
	if time.Since(lastSeen(t, db, token)) < time.Hour {
		t.Fatal("last_seen_at written too early")
	}
	if err := a.flushSeen(ctx); err != nil {
		t.Fatal(err)
	}
	if time.Since(lastSeen(t, db, token)) > time.Minute {
		t.Fatal("last_seen_at not written")
	}
	if err := a.flushSeen(ctx); err != nil { // nothing to write
		t.Fatal(err)
	}
}

func TestIdleSessionIsDropped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, db, ws, user := newAuth(t)
	a.idleDays = func(w int64) int {
		if w != ws {
			t.Errorf("idleDays called for workspace %d", w)
		}
		return 2
	}
	idle, _ := CreateSession(ctx, db, user, "ios", "old phone")
	idle2, _ := CreateSession(ctx, db, user, "android", "old tablet")
	fresh, _ := CreateSession(ctx, db, user, "macos", "mac")
	db.DB().Exec("UPDATE sessions SET last_seen_at = ? WHERE token_hash IN (?, ?)",
		time.Now().Add(-72*time.Hour), Hash(idle), Hash(idle2))

	// on request
	if code := get(a, idle); code != 401 {
		t.Fatalf("idle token: %d", code)
	}
	// in the background loop
	if err := a.dropIdle(ctx); err != nil {
		t.Fatal(err)
	}

	var n int
	db.DB().QueryRow("SELECT count(*) FROM sessions").Scan(&n)
	if n != 1 || get(a, fresh) != 200 {
		t.Fatalf("want only the fresh session left, have %d", n)
	}
}

func TestRunDropsIdleAtStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, db, _, user := newAuth(t)
	a.idleDays = func(int64) int { return 1 }
	old, _ := CreateSession(ctx, db, user, "ios", "old phone")
	db.DB().Exec("UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?", time.Now().Add(-48*time.Hour), Hash(old))

	run, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	a.Run(run) // returns when the context ends
	var n int
	db.DB().QueryRow("SELECT count(*) FROM sessions").Scan(&n)
	if n != 0 {
		t.Fatalf("idle session left: %d", n)
	}
}

// Run writes last_seen_at on its tick; without it every active user would be
// logged out after session_idle_days.
func TestRunWritesLastSeen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, db, _, user := newAuth(t)
	a.every = 20 * time.Millisecond
	token, _ := CreateSession(ctx, db, user, "ios", "phone")
	db.DB().Exec("UPDATE sessions SET last_seen_at = ?", time.Now().Add(-24*time.Hour))
	get(a, token)
	run, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	a.Run(run)
	if time.Since(lastSeen(t, db, token)) > time.Minute {
		t.Fatal("Run did not write last_seen_at")
	}
}

// session_idle_days is days: a day short of the limit works, a day past it does not.
func TestIdleDaysAreDays(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, db, _, user := newAuth(t)
	a.idleDays = func(int64) int { return 3 }
	recent, _ := CreateSession(ctx, db, user, "ios", "phone")
	old, _ := CreateSession(ctx, db, user, "macos", "mac")
	db.DB().Exec("UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?", time.Now().Add(-2*24*time.Hour), Hash(recent))
	db.DB().Exec("UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?", time.Now().Add(-4*24*time.Hour), Hash(old))
	if get(a, recent) != 200 || get(a, old) != 401 {
		t.Fatalf("on request: recent %d, old %d", get(a, recent), get(a, old))
	}
	db.DB().Exec("UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?", time.Now().Add(-2*24*time.Hour), Hash(recent))
	if err := a.dropIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if get(a, recent) != 200 {
		t.Fatal("dropIdle took a session 2 days idle with a 3 day limit")
	}
}
