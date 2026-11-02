package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
)

// fire runs the worker's reminder step once, as its tick does.
func fire(t *testing.T, srv *httptest.Server) {
	t.Helper()
	w, _ := workers.Load(srv.URL)
	if err := w.(*notify.Worker).Reminders.FireDue(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func remind(t *testing.T, srv *httptest.Server, token, messageID string) string {
	t.Helper()
	code, out := call(t, srv, "POST", "/api/reminders", token, map[string]any{
		"message_id": messageID, "remind_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	if code != 201 || out["state"] != "pending" || out["message_id"] != messageID {
		t.Fatalf("remind: %d %v", code, out)
	}
	return out["id"].(string)
}

// dueNow moves every pending reminder's time to the past.
func dueNow(t *testing.T, db *sqlite.Store) {
	t.Helper()
	if _, err := db.DB().Exec("UPDATE reminders SET remind_at = ? WHERE state = 'pending'", time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
}

// budgie is the bot's id and the user's dm with it, "" before the first reminder.
func budgie(t *testing.T, srv *httptest.Server, token string) (bot, dm string) {
	t.Helper()
	_, out := call(t, srv, "GET", "/api/users", token, nil)
	for _, u := range out["users"].([]any) {
		if u := u.(map[string]any); u["bot"] == true {
			bot = u["id"].(string)
		}
	}
	_, out = call(t, srv, "GET", "/api/channels", token, nil)
	for _, c := range out["channels"].([]any) {
		c := c.(map[string]any)
		members, _ := c["member_ids"].([]any) // dms only
		for _, m := range members {
			if bot != "" && m == bot {
				dm = c["id"].(string)
			}
		}
	}
	return bot, dm
}

func dmMessages(t *testing.T, srv *httptest.Server, token, dm string) []map[string]any {
	t.Helper()
	_, out := call(t, srv, "GET", "/api/channels/"+dm+"/messages", token, nil)
	var list []map[string]any
	for _, m := range out["messages"].([]any) {
		list = append(list, m.(map[string]any))
	}
	return list
}

func TestReminderRequests(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin) // reminder writes share the write limit
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	secret := createChannel(t, srv, admin, "secret", "private")
	msg := send(t, srv, admin, general, "lunch at noon")["id"].(string)
	hidden := send(t, srv, admin, secret, "the plan")["id"].(string)

	at := func(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339) }
	for name, body := range map[string]map[string]any{
		"past":    {"message_id": msg, "remind_at": at(-time.Minute)},
		"far":     {"message_id": msg, "remind_at": at(400 * 24 * time.Hour)},
		"no time": {"message_id": msg},
	} {
		if code, out := call(t, srv, "POST", "/api/reminders", bob, body); code != 400 || out["error"] != "invalid_input" {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	for name, id := range map[string]string{"unknown": "999999", "private": hidden} {
		if code, out := call(t, srv, "POST", "/api/reminders", bob, map[string]any{"message_id": id, "remind_at": at(time.Hour)}); code != 404 {
			t.Errorf("%s message: %d %v", name, code, out)
		}
	}
	deleted := send(t, srv, admin, general, "oops")["id"].(string)
	call(t, srv, "DELETE", "/api/messages/"+deleted, admin, nil)
	if code, _ := call(t, srv, "POST", "/api/reminders", admin, map[string]any{"message_id": deleted, "remind_at": at(time.Hour)}); code != 404 {
		t.Errorf("deleted message: %d", code)
	}

	id := remind(t, srv, bob, msg)
	if _, out := call(t, srv, "GET", "/api/reminders", bob, nil); len(out["reminders"].([]any)) != 1 {
		t.Fatalf("bob's list: %v", out)
	}
	if _, out := call(t, srv, "GET", "/api/reminders?state=open", admin, nil); len(out["reminders"].([]any)) != 0 {
		t.Fatalf("someone else's reminder listed: %v", out)
	}
	if code, _ := call(t, srv, "GET", "/api/reminders?state=x", bob, nil); code != 400 {
		t.Errorf("bad state: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/reminders", bob, "soon"); code != 400 {
		t.Errorf("not an object: %d", code)
	}
	for _, req := range [][2]string{{"POST", "/api/reminders/x/done"}, {"DELETE", "/api/reminders/x"}} {
		if code, _ := call(t, srv, req[0], req[1], bob, nil); code != 404 {
			t.Errorf("%s with a bad id: %d", req[0], code)
		}
	}
	for _, req := range [][2]string{{"POST", "/api/reminders/" + id + "/done"}, {"DELETE", "/api/reminders/" + id}} {
		if code, _ := call(t, srv, req[0], req[1], admin, nil); code != 404 {
			t.Errorf("%s by someone else: %d", req[0], code)
		}
	}
	if code, _ := call(t, srv, "POST", "/api/reminders/"+id+"/done", bob, nil); code != 204 {
		t.Fatalf("done: %d", code)
	}
	if _, out := call(t, srv, "GET", "/api/reminders?state=done", bob, nil); len(out["reminders"].([]any)) != 1 {
		t.Fatalf("done list: %v", out)
	}
	if code, _ := call(t, srv, "DELETE", "/api/reminders/"+id, bob, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}

	// the pending limit is a setting
	if code, _ := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"reminder.max_pending": 1}); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	remind(t, srv, bob, msg)
	if code, out := call(t, srv, "POST", "/api/reminders", bob, map[string]any{"message_id": msg, "remind_at": at(time.Hour)}); code != 409 || out["error"] != "too_many_reminders" {
		t.Fatalf("over the limit: %d %v", code, out)
	}
}

func TestReminderFires(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	msg := send(t, srv, admin, general, "lunch at noon")["id"].(string)
	id := remind(t, srv, bob, msg)

	fire(t, srv) // not due yet
	if _, dm := budgie(t, srv, bob); dm != "" {
		t.Fatal("fired early")
	}
	dueNow(t, db)
	fire(t, srv)
	bot, dm := budgie(t, srv, bob)
	if bot == "" || dm == "" {
		t.Fatalf("no budgie dm: bot %q dm %q", bot, dm)
	}
	list := dmMessages(t, srv, bob, dm)
	if len(list) != 1 || list[0]["user_id"] != bot || list[0]["ref_id"] != msg ||
		list[0]["body"] != "Reminder: a message from Ada in #general" {
		t.Fatalf("budgie message: %v", list)
	}
	if _, out := call(t, srv, "GET", "/api/reminders", bob, nil); out["reminders"].([]any)[0].(map[string]any)["state"] != "sent" {
		t.Fatalf("state after fire: %v", out)
	}
	var jobs int
	db.DB().QueryRow("SELECT count(*) FROM notify_jobs WHERE user_id = ? AND channel_id = ?", bobID, dm).Scan(&jobs)
	if jobs != 1 {
		t.Fatalf("push jobs for the reminder: %d", jobs)
	}

	// a crash before MarkSent: the next tick finds the message and posts nothing new
	db.DB().Exec("UPDATE reminders SET state = 'pending', sent_at = NULL WHERE id = ?", id)
	fire(t, srv)
	if list := dmMessages(t, srv, bob, dm); len(list) != 1 {
		t.Fatalf("posted twice: %d", len(list))
	}
	var state string
	db.DB().QueryRow("SELECT state FROM reminders WHERE id = ?", id).Scan(&state)
	if state != "sent" {
		t.Fatalf("state after retry: %s", state)
	}

	// the dm is budgie's only; the bot is out of reach for admins and dms
	if code, _ := call(t, srv, "POST", "/api/channels/"+dm+"/messages", bob, map[string]any{"client_id": clientID(), "body": "thanks"}); code != 403 {
		t.Fatalf("bob writes to budgie: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/users/"+bot+"/deactivate", admin, nil); code != 404 {
		t.Fatalf("deactivate the bot: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/users/"+bot+"/reset-link", admin, nil); code != 404 {
		t.Fatalf("reset link for the bot: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bot}}); code != 400 {
		t.Fatalf("dm with the bot: %d", code)
	}

	// a post that fails leaves the reminder pending for the next tick
	db.DB().Exec("UPDATE channels SET archived_at = 1 WHERE id = ?", dm)
	next := remind(t, srv, bob, msg)
	dueNow(t, db)
	fire(t, srv)
	db.DB().QueryRow("SELECT state FROM reminders WHERE id = ?", next).Scan(&state)
	if state != "pending" {
		t.Fatalf("state after a failed post: %s", state)
	}
}

// Budgie says where the message is, never what it says, and only what the
// user can still see.
func TestReminderTexts(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	carol, _ := join(t, srv, admin, "carol@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	secret := createChannel(t, srv, admin, "secret", "private")
	call(t, srv, "POST", "/api/channels/"+secret+"/members", admin, map[string]any{"user_id": bobID})
	_, out := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	direct := out["id"].(string)

	root := send(t, srv, admin, general, "lunch?")["id"].(string)
	_, reply := call(t, srv, "POST", "/api/channels/"+general+"/messages", admin,
		map[string]any{"client_id": clientID(), "body": "noon", "parent_id": root})
	own := send(t, srv, bob, general, "my note")["id"].(string)
	inDM := send(t, srv, admin, direct, "psst")["id"].(string)
	gone := send(t, srv, admin, general, "soon gone")["id"].(string)
	hidden := send(t, srv, admin, secret, "the plan")["id"].(string)
	for _, m := range []string{reply["id"].(string), own, inDM, gone, hidden} {
		remind(t, srv, bob, m)
	}
	carols := send(t, srv, admin, general, "for carol")["id"].(string)
	remind(t, srv, carol, carols)

	call(t, srv, "DELETE", "/api/messages/"+gone, admin, nil)
	call(t, srv, "DELETE", "/api/channels/"+secret+"/members/"+bobID, admin, nil)
	_, carolMe := call(t, srv, "GET", "/api/me", carol, nil)
	call(t, srv, "POST", "/api/users/"+carolMe["id"].(string)+"/deactivate", admin, nil)
	dueNow(t, db)
	fire(t, srv)

	_, dm := budgie(t, srv, bob)
	got := map[string]any{}
	for _, m := range dmMessages(t, srv, bob, dm) {
		got[m["body"].(string)] = m["ref_id"]
	}
	want := map[string]any{
		"Reminder: a message from Ada in a thread in #general": reply["id"],
		"Reminder: a message from you in #general":             own,
		"Reminder: a message from Ada in a direct message":     inDM,
		"Reminder: the message was deleted.":                   nil,
		"Reminder: you no longer have access to that message.": nil,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("texts:\n got %v\nwant %v", got, want)
	}
	// a deactivated user's reminder goes without a word
	var left int
	db.DB().QueryRow("SELECT count(*) FROM reminders WHERE message_id = ?", carols).Scan(&left)
	if left != 0 {
		t.Fatalf("deactivated user's reminder left: %d", left)
	}
	w, _ := workers.Load(srv.URL)
	if err := w.(*notify.Worker).Reminders.DropOldReminders(context.Background()); err != nil {
		t.Fatal(err)
	}
}
