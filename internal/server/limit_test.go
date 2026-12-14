package server

import (
	"encoding/json"
	"net/http"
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
	// a new recovery code shares it too; channel prefs and read cursors have their own (TestReadLimit)
	if code, _ := call(t, srv, "PUT", "/api/me/recovery", admin, map[string]any{}); code != 429 {
		t.Fatalf("recovery over the burst: %d", code)
	}
	if code, _ := call(t, srv, "PATCH", "/api/channels/"+general+"/prefs", admin, map[string]any{"muted": true}); code != 200 {
		t.Fatalf("prefs over the burst: %d", code)
	}
	if code, out := call(t, srv, "POST", "/api/channels/"+general+"/read", admin, map[string]any{"seq": 1}); code != 204 {
		t.Fatalf("read over the burst: %d %v", code, out)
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

// Read cursors and channel prefs have their own bucket: 60 at once, then 600 a minute.
// It and the message bucket do not drain each other.
func TestReadLimit(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	root := send(t, srv, admin, general, "root")["id"].(string)
	read := "/api/channels/" + general + "/read"

	// a full message bucket still lets a read through
	drained := false
	for range 20 {
		if code, _ := call(t, srv, "POST", "/api/channels/"+general+"/messages", admin, map[string]any{"client_id": clientID(), "body": "x"}); code == 429 {
			drained = true
			break
		}
	}
	if !drained {
		t.Fatal("message bucket not drained")
	}
	if code, _ := call(t, srv, "POST", read, admin, map[string]any{"seq": 1}); code != 204 {
		t.Fatalf("read with an empty message bucket: %d", code)
	}

	// bob: 60 light writes pass, the next one gets 429 with Retry-After
	for i := range 60 {
		var code int
		switch i % 3 {
		case 0:
			code, _ = call(t, srv, "POST", read, bob, map[string]any{"seq": 1})
		case 1:
			code, _ = call(t, srv, "POST", "/api/threads/"+root+"/read", bob, map[string]any{"message_id": root})
		case 2:
			code, _ = call(t, srv, "PATCH", "/api/channels/"+general+"/prefs", bob, map[string]any{"muted": false})
		}
		if code != 204 && code != 200 {
			t.Fatalf("light write %d: %d", i, code)
		}
	}
	// 600 a minute refills one token per 100ms; under -race the loop may be
	// slower than that, so allow a few extra tries (TestReadBucket pins the exact count)
	limited := false
	for range 20 {
		req, _ := http.NewRequest("POST", srv.URL+read, jsonBody(map[string]any{"seq": 1}))
		req.Header.Set("Authorization", "Bearer "+bob)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		out := decode(t, resp)
		resp.Body.Close()
		if resp.StatusCode == 429 {
			if out["error"] != "too_many_writes" || resp.Header.Get("Retry-After") == "" {
				t.Fatalf("429 body: %v retry-after=%q", out, resp.Header.Get("Retry-After"))
			}
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("reads are not limited")
	}
	// bob's message bucket is untouched
	send(t, srv, bob, general, "still here")
}

func TestReadBucket(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newReadLimit()
	l.now = func() time.Time { return now }
	for i := range 60 {
		if wait := l.take(1, 7); wait != 0 {
			t.Fatalf("take %d: wait %v", i, wait)
		}
	}
	// 600 a minute is one per 100ms
	if wait := l.take(1, 7); wait != 100*time.Millisecond {
		t.Fatalf("61st: wait %v", wait)
	}
}

// Each webhook has its own bucket: webhook.per_s at once, then as many a second.
func TestHookBucket(t *testing.T) {
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	st, err := settings.Load(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	l := newHookLimit(st)
	l.now = func() time.Time { return now }
	drain := func(id int64) {
		t.Helper()
		for i := range 10 {
			if wait := l.take(ws, id); wait != 0 {
				t.Fatalf("hook %d take %d: wait %v", id, i, wait)
			}
		}
	}
	drain(1)
	if wait := l.take(ws, 1); wait <= 0 || wait > 100*time.Millisecond {
		t.Fatalf("11th: wait %v", wait)
	}
	drain(2) // another webhook is not touched
	now = now.Add(time.Second)
	drain(1)

	now = now.Add(time.Hour)
	if err := st.Set(t.Context(), ws, admin, map[string]json.RawMessage{"webhook.per_s": json.RawMessage("1")}); err != nil {
		t.Fatal(err)
	}
	if wait := l.take(ws, 1); wait != 0 {
		t.Fatalf("after per_s 1: wait %v", wait)
	}
	if wait := l.take(ws, 1); wait == 0 {
		t.Fatal("the bucket holds more than webhook.per_s")
	}
}
