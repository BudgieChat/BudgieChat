package server

import (
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/message"
	"github.com/budgiechat/budgiechat/internal/settings"
)

func TestSync(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	sync := func(since float64, extra string) (int, map[string]any) {
		return call(t, srv, "GET", fmt.Sprintf("/api/sync?since=%d%s", int64(since), extra), bob, nil)
	}

	// an empty log: nothing for a new client, reset for one that saw something
	if code, out := sync(0, ""); code != 200 || len(out["changes"].([]any)) != 0 {
		t.Fatalf("empty log: %d %v", code, out)
	}
	if _, out := sync(5, ""); out["reset"] != true {
		t.Fatalf("empty log, since 5: %v", out)
	}

	a := send(t, srv, admin, general, "a")["id"].(string)
	// a new client gets reset and the rev to start from
	_, out := sync(0, "")
	start := out["rev"].(float64)
	if out["reset"] != true || start == 0 {
		t.Fatalf("first sync: %v", out)
	}

	b := send(t, srv, admin, general, "b")["id"].(string)
	call(t, srv, "PATCH", "/api/messages/"+a, admin, map[string]any{"body": "a, edited"})
	call(t, srv, "PUT", "/api/messages/"+a+"/reactions/"+url.PathEscape("👍"), bob, nil)
	call(t, srv, "DELETE", "/api/messages/"+b, admin, nil)
	secret := createChannel(t, srv, admin, "secret", "private")
	send(t, srv, admin, secret, "not for bob")

	// each message once, in its latest state, ordered by its last change
	_, out = sync(start, "")
	changes := out["changes"].([]any)
	if len(changes) != 2 || out["has_more"] != false {
		t.Fatalf("sync: %v", out)
	}
	first := changes[0].(map[string]any)["message"].(map[string]any)
	second := changes[1].(map[string]any)
	if first["id"] != a || first["body"] != "a, edited" || len(first["reactions"].([]any)) != 1 {
		t.Fatalf("first change: %v", first)
	}
	if second["message"].(map[string]any)["id"] != b || second["message"].(map[string]any)["deleted"] != true {
		t.Fatalf("second change: %v", second)
	}
	last := second["rev"].(float64)

	_, out = sync(start, "&limit=1")
	page := out["changes"].([]any)
	if len(page) != 1 || out["has_more"] != true {
		t.Fatalf("first page: %v", out)
	}
	_, out = sync(page[0].(map[string]any)["rev"].(float64), "")
	if len(out["changes"].([]any)) != 1 {
		t.Fatalf("second page: %v", out)
	}

	if _, out := sync(last, ""); len(out["changes"].([]any)) != 0 || out["reset"] != nil {
		t.Fatalf("up to date: %v", out)
	}
	// newer than the server: it came back from a backup
	_, out = sync(last+1000, "")
	if out["reset"] != true {
		t.Fatalf("ahead of the server: %v", out)
	}
	for _, q := range []string{"/api/sync", "/api/sync?since=-1", "/api/sync?since=0&limit=501"} {
		if code, _ := call(t, srv, "GET", q, bob, nil); code != 400 {
			t.Fatalf("%s: %d", q, code)
		}
	}

	// cleanup drops old rows; a client behind them must load again
	st, _ := settings.Load(t.Context(), db)
	db.DB().ExecContext(t.Context(), "UPDATE changes SET created_at = ?1 WHERE rev <= ?2", time.Now().Add(-31*24*time.Hour), int64(start))
	if err := message.PruneChanges(t.Context(), db, st); err != nil {
		t.Fatal(err)
	}
	var n int
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM changes WHERE rev <= ?1", int64(start)).Scan(&n)
	if n != 0 {
		t.Fatalf("old changes left: %d", n)
	}
	if _, out := sync(start, ""); out["reset"] != true {
		t.Fatalf("behind the cleanup: %v", out)
	}
}
