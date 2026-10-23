package server

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/testdb"
)

// A user writes write.burst at once, then write.per_min a minute; others are not touched.
func TestWriteLimit(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com") // the invite is admin's first write
	if code, _ := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"write.burst": 3, "write.per_min": 6}); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	general := channels(t, srv, admin)["general"]["id"].(string)
	path := "/api/channels/" + general + "/messages"
	msg := func() map[string]any { return map[string]any{"client_id": clientID(), "body": "hi"} }

	for i := range 3 {
		if code, out := call(t, srv, "POST", path, admin, msg()); code != 201 {
			t.Fatalf("send %d: %d %v", i, code, out)
		}
	}
	if code, out := call(t, srv, "POST", path, admin, msg()); code != 429 || out["error"] != "too_many_writes" {
		t.Fatalf("over the burst: %d %v", code, out)
	}
	// reactions and invites share the bucket
	if code, _ := call(t, srv, "POST", "/api/invites", admin, map[string]any{}); code != 429 {
		t.Fatalf("invite over the burst: %d", code)
	}
	if code, _ := call(t, srv, "POST", path, bob, msg()); code != 201 {
		t.Fatalf("another user: %d", code)
	}
}

// unlimited lifts the write limit for a test that writes in bulk.
func unlimited(t *testing.T, srv *httptest.Server, admin string) {
	t.Helper()
	if code, _ := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"write.burst": 1000, "write.per_min": 6000}); code != 200 {
		t.Fatalf("settings: %d", code)
	}
}

func TestWriteBucket(t *testing.T) {
	st, err := settings.Load(t.Context(), testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	l := newWriteLimit(st)
	l.now = func() time.Time { return now }
	for i := range 10 {
		if wait := l.take(1, 7); wait != 0 {
			t.Fatalf("take %d: wait %v", i, wait)
		}
	}
	// 60 a minute is one a second
	if wait := l.take(1, 7); wait != time.Second {
		t.Fatalf("empty: wait %v", wait)
	}
	now = now.Add(500 * time.Millisecond)
	if wait := l.take(1, 7); wait != 500*time.Millisecond {
		t.Fatalf("half refilled: wait %v", wait)
	}
	now = now.Add(time.Hour)
	for i := range 10 {
		if wait := l.take(1, 7); wait != 0 {
			t.Fatalf("after an hour, take %d: wait %v", i, wait)
		}
	}
	if wait := l.take(1, 7); wait == 0 {
		t.Fatal("the bucket holds more than the burst")
	}
}
