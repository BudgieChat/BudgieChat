package server

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestEditMessage(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	_, carolID := join(t, srv, admin, "carol@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	id := send(t, srv, admin, general, "hi <@"+bobID+">")["id"].(string)
	mentioned := func() string {
		var ids []string
		rows, _ := db.DB().QueryContext(t.Context(), "SELECT CAST(user_id AS TEXT) FROM mentions WHERE message_id = ?1 ORDER BY user_id", id)
		for rows.Next() {
			var s string
			rows.Scan(&s)
			ids = append(ids, s)
		}
		return strings.Join(ids, ",")
	}
	if mentioned() != bobID {
		t.Fatalf("mentions before edit: %s", mentioned())
	}

	if code, _ := call(t, srv, "PATCH", "/api/messages/"+id, bob, map[string]any{"body": "mine now"}); code != 403 {
		t.Fatalf("edit by another: %d", code)
	}
	code, out := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"body": "hi <@" + carolID + ">"})
	if code != 200 || out["edited_at"] == nil || out["body"] != "hi <@"+carolID+">" {
		t.Fatalf("edit: %d %v", code, out)
	}
	// mentions follow the new body
	if mentioned() != carolID {
		t.Fatalf("mentions after edit: %s", mentioned())
	}
	for _, body := range []string{" ", strings.Repeat("a", 20001)} {
		if code, _ := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"body": body}); code != 400 {
			t.Fatalf("bad body: %d", code)
		}
	}
	if code, _ := call(t, srv, "PATCH", "/api/messages/999999", admin, map[string]any{"body": "x"}); code != 404 {
		t.Fatalf("unknown message: %d", code)
	}
	var n int
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM changes WHERE message_id = ?1", id).Scan(&n)
	if n != 2 {
		t.Fatalf("changes: %d", n)
	}
}

func TestDeleteMessage(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	id := send(t, srv, admin, general, "secret plan <@"+bobID+">")["id"].(string)
	thumbs := "/api/messages/" + id + "/reactions/" + url.PathEscape("👍")
	call(t, srv, "PUT", thumbs, bob, nil)

	if code, _ := call(t, srv, "DELETE", "/api/messages/"+id, bob, nil); code != 403 {
		t.Fatalf("delete by another member: %d", code)
	}
	for range 2 { // deleting twice is fine
		if code, _ := call(t, srv, "DELETE", "/api/messages/"+id, admin, nil); code != 204 {
			t.Fatalf("delete: %d", code)
		}
	}
	_, out := call(t, srv, "GET", "/api/channels/"+general+"/messages", bob, nil)
	m := out["messages"].([]any)[0].(map[string]any)
	if m["deleted"] != true || m["body"] != "" || fmt.Sprint(m["reactions"]) != "[]" || m["seq"] != 1.0 {
		t.Fatalf("deleted message: %v", m)
	}
	var mentions, changes int
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM mentions WHERE message_id = ?1", id).Scan(&mentions)
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM changes WHERE message_id = ?1", id).Scan(&changes)
	if mentions != 0 || changes != 3 { // send, reaction, delete
		t.Fatalf("mentions %d, changes %d", mentions, changes)
	}
	if code, _ := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"body": "back"}); code != 404 {
		t.Fatalf("edit deleted: %d", code)
	}
	if code, _ := call(t, srv, "PUT", thumbs, bob, nil); code != 404 {
		t.Fatalf("react to deleted: %d", code)
	}

	// admins can delete anyone's message
	bobs := send(t, srv, bob, general, "oops")["id"].(string)
	if code, _ := call(t, srv, "DELETE", "/api/messages/"+bobs, admin, nil); code != 204 {
		t.Fatalf("admin deletes: %d", code)
	}
}

func TestReactions(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	id := send(t, srv, admin, general, "ship it?")["id"].(string)
	thumbs := "/api/messages/" + id + "/reactions/" + url.PathEscape("👍")

	// counts updates of the message row; writes all go through this one connection
	for _, q := range []string{"CREATE TEMP TABLE row_updates (n INTEGER)",
		"CREATE TEMP TRIGGER row_touched AFTER UPDATE ON messages WHEN old.id = " + id + " BEGIN INSERT INTO row_updates VALUES (1); END"} {
		if _, err := db.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, token := range []string{admin, bob, bob} { // the second one from bob changes nothing
		if code, _ := call(t, srv, "PUT", thumbs, token, nil); code != 204 {
			t.Fatalf("react: %d", code)
		}
	}
	call(t, srv, "PUT", "/api/messages/"+id+"/reactions/"+url.PathEscape("🎉"), bob, nil)
	reactions := func() string {
		_, out := call(t, srv, "GET", "/api/channels/"+general+"/messages", admin, nil)
		return fmt.Sprint(out["messages"].([]any)[0].(map[string]any)["reactions"])
	}
	want := fmt.Sprintf("[map[emoji:👍 user_ids:[%s %s]] map[emoji:🎉 user_ids:[%s]]]", me["id"], bobID, bobID)
	if got := reactions(); got != want {
		t.Fatalf("reactions:\n got %s\nwant %s", got, want)
	}

	call(t, srv, "DELETE", thumbs, bob, nil)
	if code, _ := call(t, srv, "DELETE", thumbs, bob, nil); code != 204 {
		t.Fatalf("remove twice: %d", code)
	}
	if got := reactions(); !strings.HasPrefix(got, fmt.Sprintf("[map[emoji:👍 user_ids:[%s]]", me["id"])) {
		t.Fatalf("after remove: %s", got)
	}

	// only reactions and changes are written, never the message row
	var updates, changes int
	if err := db.DB().QueryRow("SELECT count(*) FROM row_updates").Scan(&updates); err != nil {
		t.Fatal(err)
	}
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM changes WHERE message_id = ?1", id).Scan(&changes)
	if updates != 0 || changes != 5 { // send, 2 adds, 🎉, 1 remove
		t.Fatalf("row updated %d times, changes %d", updates, changes)
	}

	if code, _ := call(t, srv, "PUT", "/api/messages/"+id+"/reactions/"+url.PathEscape("a b"), bob, nil); code != 400 {
		t.Fatalf("bad emoji: %d", code)
	}
	if code, _ := call(t, srv, "PUT", "/api/messages/"+id+"/reactions/"+strings.Repeat("x", 64), bob, nil); code != 204 {
		t.Fatalf("64 byte emoji: %d", code)
	}
	if code, out := call(t, srv, "PUT", "/api/messages/"+id+"/reactions/"+strings.Repeat("x", 65), bob, nil); code != 400 || out["error"] != "invalid_input" {
		t.Fatalf("65 byte emoji: %d %v", code, out)
	}
	random := createChannel(t, srv, admin, "random", "public")
	other := send(t, srv, admin, random, "hi")["id"].(string)
	if code, _ := call(t, srv, "PUT", "/api/messages/"+other+"/reactions/x", bob, nil); code != 403 {
		t.Fatalf("react without joining: %d", code)
	}
	secret := createChannel(t, srv, admin, "secret", "private")
	hidden := send(t, srv, admin, secret, "psst")["id"].(string)
	if code, _ := call(t, srv, "PUT", "/api/messages/"+hidden+"/reactions/x", bob, nil); code != 404 {
		t.Fatalf("react in a private channel: %d", code)
	}
}

func TestEditHereAndThread(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	_, carolID := join(t, srv, admin, "carol@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	dial(t, srv, bob) // bob is online, carol is not

	// an edit to <!here> mentions the members online right now
	id := send(t, srv, admin, general, "standup")["id"].(string)
	call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"body": "<!here> standup"})
	var who []string
	rows, _ := db.DB().QueryContext(t.Context(), "SELECT CAST(user_id AS TEXT) FROM mentions WHERE message_id = ?1", id)
	for rows.Next() {
		var s string
		rows.Scan(&s)
		who = append(who, s)
	}
	if len(who) != 1 || who[0] != bobID {
		t.Fatalf("here mentions: %v", who)
	}

	// someone newly mentioned in an edited reply follows the thread
	_, reply := call(t, srv, "POST", "/api/channels/"+general+"/messages", admin, map[string]any{"client_id": clientID(), "body": "ok", "parent_id": id})
	call(t, srv, "PATCH", "/api/messages/"+reply["id"].(string), admin, map[string]any{"body": "ok <@" + carolID + ">"})
	var follows bool
	db.DB().QueryRowContext(t.Context(), "SELECT EXISTS (SELECT 1 FROM thread_follows WHERE root_id = ?1 AND user_id = ?2)", id, carolID).Scan(&follows)
	if !follows {
		t.Fatal("carol does not follow the thread")
	}
}

// Edits in a row each come back with their own body, even when two land in
// the same millisecond.
func TestQuickEdits(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	general := channels(t, srv, admin)["general"]["id"].(string)
	id := send(t, srv, admin, general, "v0")["id"].(string)
	for i := range 50 {
		body := fmt.Sprintf("edit%d", i)
		code, out := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"body": body})
		if code != 200 || out["body"] != body {
			t.Fatalf("edit %d: %d %v", i, code, out["body"])
		}
	}
}

// After leaving a channel you can no longer edit your messages there (and so
// mention its members again) or react.
func TestEditAfterLeaving(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	ch := createChannel(t, srv, admin, "lunch", "public")
	if code, _ := call(t, srv, "POST", "/api/channels/"+ch+"/join", bob, nil); code != 200 {
		t.Fatalf("join: %d", code)
	}
	id := send(t, srv, bob, ch, "mine")["id"].(string)
	if code, _ := call(t, srv, "POST", "/api/channels/"+ch+"/leave", bob, nil); code != 204 {
		t.Fatalf("leave: %d", code)
	}
	if code, out := call(t, srv, "PATCH", "/api/messages/"+id, bob, map[string]any{"body": "<!channel>"}); code != 403 || out["error"] != "not_a_member" {
		t.Fatalf("edit after leaving: %d %v", code, out)
	}
	if code, out := call(t, srv, "PUT", "/api/messages/"+id+"/reactions/x", bob, nil); code != 403 || out["error"] != "not_a_member" {
		t.Fatalf("react after leaving: %d %v", code, out)
	}
}

// A reply in a dm reaches every member, so every member follows the thread:
// the push job survives and the reply counts as unread.
func TestDMThreadFollowed(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	carol, carolID := join(t, srv, admin, "carol@example.com")
	_, dm := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID, carolID}})
	dmID := dm["id"].(string)
	root := send(t, srv, admin, dmID, "lunch?")["id"].(string)
	code, out := call(t, srv, "POST", "/api/channels/"+dmID+"/messages", bob, map[string]any{"client_id": clientID(), "e2e": sealedFor(t, srv, bob, dmID), "parent_id": root})
	if code != 201 {
		t.Fatalf("reply: %d %v", code, out)
	}
	reply := out["id"].(string)
	var follows, jobs int
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM thread_follows WHERE root_id = ?1 AND user_id = ?2", root, carolID).Scan(&follows)
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM notify_jobs WHERE root_id = ?1 AND user_id = ?2", root, carolID).Scan(&jobs)
	if follows != 1 || jobs != 1 {
		t.Fatalf("carol follows %d, jobs %d", follows, jobs)
	}
	if c := channels(t, srv, carol)[""]; c == nil || c["thread_unread"] != 1.0 { // a dm has no name
		t.Fatalf("carol's dm: %v", c)
	}
	// reading the thread now works for her and ends the job
	if code, _ := call(t, srv, "POST", "/api/threads/"+root+"/read", carol, map[string]any{"message_id": reply}); code != 204 {
		t.Fatalf("read: %d", code)
	}
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM notify_jobs WHERE root_id = ?1 AND user_id = ?2", root, carolID).Scan(&jobs)
	if jobs != 0 {
		t.Fatalf("job after read: %d", jobs)
	}
}

// Deleting a reply changes its root: the root gets a change and an event too.
func TestDeleteReplyUpdatesRoot(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	root := send(t, srv, admin, general, "lunch?")["id"].(string)
	_, out := call(t, srv, "POST", "/api/channels/"+general+"/messages", admin, map[string]any{"client_id": clientID(), "body": "yes", "parent_id": root})
	reply := out["id"].(string)
	ws := dial(t, srv, admin)
	if code, _ := call(t, srv, "DELETE", "/api/messages/"+reply, admin, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	for _, want := range []string{reply, root} {
		e := next(t, ws)
		if m := e["message"].(map[string]any); e["type"] != "message.updated" || m["id"] != want {
			t.Fatalf("event for %s: %v", want, e)
		}
		if want == root && e["message"].(map[string]any)["reply_count"] != 0.0 {
			t.Fatalf("root after delete: %v", e)
		}
	}
	var n int
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM changes WHERE message_id = ?1", root).Scan(&n)
	if n != 3 { // sent, reply, reply deleted
		t.Fatalf("root changes: %d", n)
	}
}

// An edit notifies only the people it newly mentions. Fixing a typo in a
// message that mentions the channel must not buzz every phone again.
func TestEditNotifiesOnlyNewMentions(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	_, carolID := join(t, srv, admin, "carol@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	// how many messages the user's pending notification of #general counts, 0 for none
	pending := func(user string) int {
		var n int
		db.DB().QueryRowContext(t.Context(), "SELECT coalesce(sum(msg_count), 0) FROM notify_jobs WHERE user_id = ?1 AND channel_id = ?2",
			user, general).Scan(&n)
		return n
	}
	edit := func(id, body string) {
		t.Helper()
		if code, out := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"body": body}); code != 200 {
			t.Fatalf("edit to %q: %d %v", body, code, out)
		}
	}

	m := send(t, srv, admin, general, "<@"+bobID+"> deploy at 5")
	id := m["id"].(string)
	if pending(bobID) != 1 || pending(carolID) != 0 {
		t.Fatalf("after the send: bob %d, carol %d", pending(bobID), pending(carolID))
	}
	// still unread: the typo fix is the same notification, not a second one
	edit(id, "<@"+bobID+"> deploy at 6")
	if pending(bobID) != 1 {
		t.Fatalf("bob's unread notification counts %d messages after an edit", pending(bobID))
	}
	// bob read it: another fix does not bring the notification back
	if code, _ := call(t, srv, "POST", "/api/channels/"+general+"/read", bob, map[string]any{"seq": m["seq"]}); code != 204 {
		t.Fatalf("read: %d", code)
	}
	edit(id, "<@"+bobID+"> deploy at 7")
	if pending(bobID) != 0 {
		t.Fatalf("bob was notified again by an edit: %d", pending(bobID))
	}
	// carol is new in the text: she is notified, bob is not
	edit(id, "<@"+bobID+"> <@"+carolID+"> deploy at 7")
	if pending(bobID) != 0 || pending(carolID) != 1 {
		t.Fatalf("after mentioning carol: bob %d, carol %d", pending(bobID), pending(carolID))
	}

	// the same for a mention of the whole channel
	all := send(t, srv, admin, general, "<!channel> lunch")
	if code, _ := call(t, srv, "POST", "/api/channels/"+general+"/read", bob, map[string]any{"seq": all["seq"]}); code != 204 {
		t.Fatalf("read: %d", code)
	}
	edit(all["id"].(string), "<!channel> lunch at noon")
	if pending(bobID) != 0 {
		t.Fatalf("bob was notified again by an edit of a channel mention: %d", pending(bobID))
	}
}
