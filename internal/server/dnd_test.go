package server

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
)

// heldJob is bob's job in a channel: held, urgent, and seconds to run_at; ok false for none.
func heldJob(t *testing.T, db *sqlite.Store, user, channel string) (held, urgent bool, wait float64, ok bool) {
	t.Helper()
	err := db.DB().QueryRowContext(t.Context(), `SELECT held, urgent, (run_at - unixepoch('subsec') * 1000) / 1000.0
		FROM notify_jobs WHERE user_id = ?1 AND channel_id = ?2 AND root_id = 0`, user, channel).Scan(&held, &urgent, &wait)
	return held, urgent, wait, err == nil
}

func runWorker(t *testing.T, srv *httptest.Server) {
	t.Helper()
	w, _ := workers.Load(srv.URL)
	if _, err := w.(*notify.Worker).Once(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestDNDAndUrgent(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	_, dm := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	dmID := dm["id"].(string)
	general := channels(t, srv, admin)["general"]["id"].(string)

	// until turned off; no Pro, so no dnd modes
	if code, me := call(t, srv, "PATCH", "/api/me", bob, map[string]any{"dnd": map[string]any{}}); code != 200 ||
		me["dnd"].(map[string]any)["until"] != nil || me["dnd"].(map[string]any)["since"] == nil {
		t.Fatalf("dnd: %d %v", code, me)
	}
	if code, out := call(t, srv, "PATCH", "/api/me", bob, map[string]any{"dnd": map[string]any{"mode": "focus"}}); code != 403 || out["error"] != "license_required" {
		t.Fatalf("a mode without pro: %d %v", code, out)
	}

	send(t, srv, admin, dmID, "quiet one")
	if _, _, _, ok := heldJob(t, db, bobID, dmID); ok {
		t.Fatal("a job under dnd")
	}
	path := "/api/channels/" + dmID + "/messages"
	urgentID := clientID()
	sealed := sealedFor(t, srv, admin, dmID)
	if code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": urgentID, "e2e": sealed, "urgent": true}); code != 201 {
		t.Fatalf("urgent: %d %v", code, out)
	}
	// a retry of it is not a second urgent message
	if code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": urgentID, "e2e": sealed, "urgent": true}); code != 200 {
		t.Fatalf("urgent retry: %d %v", code, out)
	}
	if held, urgent, _, ok := heldJob(t, db, bobID, dmID); !ok || held || !urgent {
		t.Fatalf("urgent job: %v %v %v", ok, held, urgent)
	}
	if code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "body": "again", "urgent": true}); code != 429 || out["error"] != "urgent_too_soon" {
		t.Fatalf("second urgent: %d %v", code, out)
	}
	if code, _ := call(t, srv, "POST", "/api/channels/"+general+"/messages", admin, map[string]any{"client_id": clientID(), "body": "hey", "urgent": true}); code != 400 {
		t.Fatalf("urgent in a channel: %d", code)
	}
}

// An urgent message that fails gives its slot back.
func TestFailedUrgentKeepsSlot(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	_, bobID := join(t, srv, admin, "bob@example.com")
	_, dm := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	path := "/api/channels/" + dm["id"].(string) + "/messages"
	if code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "e2e": sealedFor(t, srv, admin, dm["id"].(string)), "urgent": true, "parent_id": "999999"}); code != 400 {
		t.Fatalf("urgent with a bad parent: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "e2e": sealedFor(t, srv, admin, dm["id"].(string)), "urgent": true}); code != 201 {
		t.Fatalf("urgent after a failed one: %d %v", code, out)
	}
}

func TestFocusDigest(t *testing.T) {
	t.Parallel()
	pushes := make(recorder, 8)
	srv, db := start(t, pushes, fakePro{})
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	uid := me["workspace"].(map[string]any)["uid"].(string)
	call(t, srv, "PUT", "/api/admin/license", admin, map[string]any{"license": "ok|" + uid + "|2099-01-01T00:00:00Z"})
	bob, bobID := join(t, srv, admin, "bob@example.com")
	_, out := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	dm := out["id"].(string)
	bobWS := dial(t, srv, bob)
	_, phone := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": "bob@example.com", "auth_key": authKey("bob password"), "device": map[string]string{"platform": "ios", "name": "iPhone"}})
	if code, _ := call(t, srv, "PUT", "/api/me/push-token", phone["token"].(string), map[string]any{"token": "abc123"}); code != 204 {
		t.Fatalf("push token: %d", code)
	}

	// fakePro is quiet for the first hour
	if code, me := call(t, srv, "PATCH", "/api/me", bob, map[string]any{"dnd": map[string]any{"mode": "focus"}}); code != 200 ||
		me["dnd"].(map[string]any)["mode"] != "focus" {
		t.Fatalf("focus: %d %v", code, me)
	}
	next(t, bobWS) // user.updated
	send(t, srv, admin, dm, "one")
	send(t, srv, admin, dm, "two")
	for range 2 {
		if e := next(t, bobWS); e["type"] != "message.new" || e["notify"] != false {
			t.Fatalf("quiet phase: %v", e)
		}
	}
	if held, _, wait, ok := heldJob(t, db, bobID, dm); !ok || !held || wait < 3500 {
		t.Fatalf("held job: %v %v %v", ok, held, wait)
	}

	// a new end time keeps the cycle
	_, me = call(t, srv, "GET", "/api/me", bob, nil)
	since := me["dnd"].(map[string]any)["since"]
	_, me = call(t, srv, "PATCH", "/api/me", bob, map[string]any{"dnd": map[string]any{"mode": "focus", "until": time.Now().Add(4 * time.Hour).Format(time.RFC3339)}})
	if me["dnd"].(map[string]any)["since"] != since {
		t.Fatalf("since moved: %v, was %v", me["dnd"], since)
	}
	next(t, bobWS) // user.updated

	// the break: one digest for both messages, and the job is gone
	db.DB().ExecContext(t.Context(), "UPDATE users SET dnd_since = ?1 WHERE id = ?2", time.Now().Add(-90*time.Minute), bobID)
	db.DB().ExecContext(t.Context(), "UPDATE notify_jobs SET run_at = ?1", time.Now().Add(-time.Second))
	runWorker(t, srv)
	if e := next(t, bobWS); e["type"] != "dnd.digest" || e["count"] != float64(2) {
		t.Fatalf("digest: %v", e)
	}
	// the test worker sees no device in use, so the phone gets it too
	if p := <-pushes; p.Data["kind"] != "digest" || p.Data["count"] != "2" || p.Data["channel_id"] != "" || p.Collapse != "d:"+uid {
		t.Fatalf("digest push: %+v", p)
	}
	if _, _, _, ok := heldJob(t, db, bobID, dm); ok {
		t.Fatal("job after the digest")
	}

	// the mode turned into plain dnd: what waited still shows once
	db.DB().ExecContext(t.Context(), "UPDATE users SET dnd_since = ?1 WHERE id = ?2", time.Now(), bobID)
	send(t, srv, admin, dm, "held")
	next(t, bobWS)
	call(t, srv, "PATCH", "/api/me", bob, map[string]any{"dnd": map[string]any{}})
	next(t, bobWS) // user.updated
	runWorker(t, srv)
	if e := next(t, bobWS); e["type"] != "dnd.digest" || e["count"] != float64(1) {
		t.Fatalf("digest on plain dnd: %v", e)
	}
	<-pushes
	call(t, srv, "PATCH", "/api/me", bob, map[string]any{"dnd": map[string]any{"mode": "focus"}})
	next(t, bobWS)

	// turning dnd off sends what was held right away
	db.DB().ExecContext(t.Context(), "UPDATE users SET dnd_since = ?1 WHERE id = ?2", time.Now(), bobID)
	send(t, srv, admin, dm, "three")
	next(t, bobWS)
	call(t, srv, "PATCH", "/api/me", bob, map[string]any{"dnd": nil})
	next(t, bobWS) // user.updated
	runWorker(t, srv)
	if e := next(t, bobWS); e["type"] != "dnd.digest" || e["count"] != float64(1) {
		t.Fatalf("digest after dnd off: %v", e)
	}
}
