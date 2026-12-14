package server

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

var uuidN atomic.Int64

// clientID gives a valid uuid; tests only need them to be different.
func clientID() string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", uuidN.Add(1))
}

func send(t *testing.T, srv *httptest.Server, token, channel, body string) map[string]any {
	t.Helper()
	msg := map[string]any{"client_id": clientID(), "body": body}
	if isDM(t, srv, token, channel) {
		// a dm takes only envelopes: the body never reaches the server
		msg = map[string]any{"client_id": clientID(), "e2e": sealedFor(t, srv, token, channel)}
	}
	code, out := call(t, srv, "POST", "/api/channels/"+channel+"/messages", token, msg)
	if code != 201 {
		t.Fatalf("send: %d %v", code, out)
	}
	return out
}

// isDM says whether the caller's channel is a dm.
func isDM(t *testing.T, srv *httptest.Server, token, channel string) bool {
	t.Helper()
	_, out := call(t, srv, "GET", "/api/channels", token, nil)
	for _, c := range out["channels"].([]any) {
		if c := c.(map[string]any); c["id"] == channel {
			return c["kind"] == "dm"
		}
	}
	return false
}

// sealedFor is an envelope from the caller to every active member of the dm.
func sealedFor(t *testing.T, srv *httptest.Server, token, dm string) map[string]any {
	t.Helper()
	_, members := call(t, srv, "GET", "/api/channels/"+dm+"/members", token, nil)
	_, users := call(t, srv, "GET", "/api/users", token, nil)
	kids := map[string]string{}
	for _, u := range users["users"].([]any) {
		if u := u.(map[string]any); u["key"] != nil && u["deactivated"] != true {
			kids[u["id"].(string)] = u["key"].(map[string]any)["kid"].(string)
		}
	}
	copies := map[string]string{}
	for _, m := range members["user_ids"].([]any) {
		id := m.(string)
		if kid, ok := kids[id]; ok {
			copies[id] = kid
		}
	}
	return env(kids[myID(t, srv, token)], copies)
}

// An app that got a push with only ids gets the message and the names here.
func TestGetMessage(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	secret := createChannel(t, srv, admin, "secret", "private")
	news := createChannel(t, srv, admin, "news", "public")
	hidden := send(t, srv, admin, secret, "the plan")["id"].(string)
	ping := send(t, srv, admin, news, "<@"+bobID+"> look")["id"].(string)

	// the push text writes a mention with the name, not the id in the body
	if code, out := call(t, srv, "GET", "/api/messages/"+ping, admin, nil); code != 200 ||
		out["names"] == nil || out["names"].(map[string]any)[bobID] != "Bob" {
		t.Fatalf("mention names: %d %v", code, out)
	}
	open := send(t, srv, admin, news, "hello")["id"].(string)

	code, out := call(t, srv, "GET", "/api/messages/"+hidden, admin, nil)
	if code != 200 || out["message"].(map[string]any)["body"] != "the plan" || out["sender_name"] != "Ada" ||
		out["channel"].(map[string]any)["name"] != "secret" || out["channel"].(map[string]any)["kind"] != "private" {
		t.Fatalf("member: %d %v", code, out)
	}
	if code, out := call(t, srv, "GET", "/api/messages/"+hidden, bob, nil); code != 404 || out["error"] != "not_found" {
		t.Errorf("private channel he is not in: %d %v", code, out)
	}
	// a public channel reads without joining; there is no channel row for him
	if code, out := call(t, srv, "GET", "/api/messages/"+open, bob, nil); code != 200 || out["channel"] != nil ||
		out["message"].(map[string]any)["body"] != "hello" {
		t.Errorf("public channel: %d %v", code, out)
	}
	if code, _ := call(t, srv, "GET", "/api/messages/999999", admin, nil); code != 404 {
		t.Errorf("no such message: %d", code)
	}
}

func TestSendAndList(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	path := "/api/channels/" + general + "/messages"

	body := map[string]any{"client_id": "0B6E2F3A-1C2D-4E5F-8A9B-0C1D2E3F4A5B", "body": "hello *world*"}
	code, first := call(t, srv, "POST", path, admin, body)
	if code != 201 || first["seq"] != 1.0 || first["body"] != "hello *world*" || first["parent_id"] != nil {
		t.Fatalf("send: %d %v", code, first)
	}
	if first["client_id"] != "0b6e2f3a-1c2d-4e5f-8a9b-0c1d2e3f4a5b" {
		t.Fatalf("client_id is not canonical: %v", first["client_id"])
	}
	// a retry gets the same message back
	if code, again := call(t, srv, "POST", path, admin, body); code != 200 || again["id"] != first["id"] {
		t.Fatalf("retry: %d %v", code, again)
	}

	for i := 2; i <= 5; i++ {
		send(t, srv, admin, general, fmt.Sprint("message ", i))
	}
	code, out := call(t, srv, "GET", path+"?limit=3", admin, nil)
	msgs := out["messages"].([]any)
	if code != 200 || len(msgs) != 3 || out["has_more"] != true || msgs[0].(map[string]any)["seq"] != 3.0 {
		t.Fatalf("last page: %d %v", code, out)
	}
	oldest := msgs[0].(map[string]any)["id"].(string)
	_, out = call(t, srv, "GET", path+"?limit=3&before="+oldest, admin, nil)
	if msgs := out["messages"].([]any); len(msgs) != 2 || out["has_more"] != false || msgs[1].(map[string]any)["seq"] != 2.0 {
		t.Fatalf("first page: %v", out)
	}
	// a page that holds exactly what is left has no more
	if _, out := call(t, srv, "GET", path+"?limit=5", admin, nil); len(out["messages"].([]any)) != 5 || out["has_more"] != false {
		t.Fatalf("exactly limit: %v", out)
	}
	if _, out := call(t, srv, "GET", path+"?limit=4", admin, nil); len(out["messages"].([]any)) != 4 || out["has_more"] != true {
		t.Fatalf("one over limit: %v", out)
	}

	for _, q := range []string{"?limit=0", "?limit=x", "?before=999999"} {
		if code, _ := call(t, srv, "GET", path+q, admin, nil); code != 400 {
			t.Fatalf("%s: %d", q, code)
		}
	}
}

func TestSendRejects(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	path := "/api/channels/" + general + "/messages"

	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"message.max_chars": 500})
	for _, body := range []map[string]any{
		{"client_id": "not a uuid", "body": "hi"},
		{"client_id": clientID(), "body": "  \n "},
		{"client_id": clientID(), "body": strings.Repeat("ç", 501)},
	} {
		if code, out := call(t, srv, "POST", path, admin, body); code != 400 {
			t.Fatalf("%v: %d %v", body["client_id"], code, out)
		}
	}
	if code, _ := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "body": strings.Repeat("ç", 500)}); code != 201 {
		t.Fatalf("500 characters: %d", code)
	}
}

// A client_id is one message: sent again to another channel it is refused, not
// answered with the first message.
func TestRetryInAnotherChannel(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	other := createChannel(t, srv, admin, "other", "public")
	body := map[string]any{"client_id": clientID(), "body": "hello"}
	if code, out := call(t, srv, "POST", "/api/channels/"+general+"/messages", admin, body); code != 201 {
		t.Fatalf("send: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/channels/"+other+"/messages", admin, body); code != 403 || out["error"] != "not_a_member" {
		t.Fatalf("same client_id in another channel: %d %v", code, out)
	}
	if _, out := call(t, srv, "GET", "/api/channels/"+other+"/messages", admin, nil); len(out["messages"].([]any)) != 0 {
		t.Fatalf("other channel: %v", out)
	}
}

func TestMessageAccess(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	public := createChannel(t, srv, admin, "random", "public")
	private := createChannel(t, srv, admin, "secret", "private")
	send(t, srv, admin, public, "hi")
	send(t, srv, admin, private, "psst")

	// a public channel can be read without joining, but not written
	if code, out := call(t, srv, "GET", "/api/channels/"+public+"/messages", bob, nil); code != 200 || len(out["messages"].([]any)) != 1 {
		t.Fatalf("read public: %d %v", code, out)
	}
	code, out := call(t, srv, "POST", "/api/channels/"+public+"/messages", bob, map[string]any{"client_id": clientID(), "body": "hey"})
	if code != 403 || out["error"] != "not_a_member" {
		t.Fatalf("write public: %d %v", code, out)
	}
	// a private channel does not exist for outsiders
	if code, _ := call(t, srv, "GET", "/api/channels/"+private+"/messages", bob, nil); code != 404 {
		t.Fatalf("read private: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/channels/"+private+"/messages", bob, map[string]any{"client_id": clientID(), "body": "hey"}); code != 404 {
		t.Fatalf("write private: %d", code)
	}
}

func TestThreadReplies(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	path := "/api/channels/" + general + "/messages"

	root := send(t, srv, admin, general, "lunch?")["id"].(string)
	for _, body := range []string{"yes", "no"} {
		code, out := call(t, srv, "POST", path, bob, map[string]any{"client_id": clientID(), "body": body, "parent_id": root})
		if code != 201 || out["parent_id"] != root || out["seq"] != nil {
			t.Fatalf("reply: %d %v", code, out)
		}
	}

	// replies are not in the channel list; the root shows the count
	_, out := call(t, srv, "GET", path, admin, nil)
	msgs := out["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["reply_count"] != 2.0 || msgs[0].(map[string]any)["last_reply_at"] == nil {
		t.Fatalf("channel list: %v", out)
	}

	code, out := call(t, srv, "GET", "/api/messages/"+root+"/replies?limit=1", bob, nil)
	replies := out["replies"].([]any)
	if code != 200 || out["root"].(map[string]any)["id"] != root || len(replies) != 1 || out["has_more"] != true {
		t.Fatalf("replies: %d %v", code, out)
	}
	first := replies[0].(map[string]any)
	_, out = call(t, srv, "GET", "/api/messages/"+root+"/replies?after="+first["id"].(string), bob, nil)
	if replies := out["replies"].([]any); len(replies) != 1 || replies[0].(map[string]any)["body"] != "no" || out["has_more"] != false {
		t.Fatalf("second page: %v", out)
	}

	if code, _ := call(t, srv, "GET", "/api/messages/"+first["id"].(string)+"/replies", bob, nil); code != 404 {
		t.Fatalf("replies of a reply: %d", code)
	}
	if code, _ := call(t, srv, "GET", "/api/messages/999999/replies", bob, nil); code != 404 {
		t.Fatalf("unknown root: %d", code)
	}
	if code, _ := call(t, srv, "GET", "/api/messages/"+root+"/replies?limit=500", bob, nil); code != 400 {
		t.Fatalf("bad limit: %d", code)
	}
	if code, _ := call(t, srv, "POST", path, bob, map[string]any{"client_id": clientID(), "body": "x", "parent_id": first["id"]}); code != 400 {
		t.Fatalf("reply to a reply: %d", code)
	}

	// a deleted root takes no new replies
	gone := send(t, srv, admin, general, "old news")["id"].(string)
	if code, _ := call(t, srv, "DELETE", "/api/messages/"+gone, admin, nil); code != 204 {
		t.Fatalf("delete root: %d", code)
	}
	if code, out := call(t, srv, "POST", path, bob, map[string]any{"client_id": clientID(), "body": "x", "parent_id": gone}); code != 400 || out["error"] != "invalid_input" {
		t.Fatalf("reply to a deleted root: %d %v", code, out)
	}

	// a private thread does not exist for outsiders
	secret := createChannel(t, srv, admin, "secret", "private")
	hidden := send(t, srv, admin, secret, "psst")["id"].(string)
	if code, _ := call(t, srv, "GET", "/api/messages/"+hidden+"/replies", bob, nil); code != 404 {
		t.Fatalf("private replies: %d", code)
	}
}

func TestSearch(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	secret := createChannel(t, srv, admin, "secret", "private")
	search := func(token, q string) (int, []any, map[string]any) {
		code, out := call(t, srv, "GET", "/api/search?q="+url.QueryEscape(q), token, nil)
		list, _ := out["messages"].([]any)
		return code, list, out
	}

	send(t, srv, admin, general, "Deployed on Friday")
	gone := send(t, srv, admin, general, "deploy plan, old")["id"].(string)
	send(t, srv, admin, secret, "deploy the secret thing")
	call(t, srv, "DELETE", "/api/messages/"+gone, admin, nil)

	// prefixes match, case does not matter, deleted text is gone
	if _, list, _ := search(bob, "DEPLOY fri"); len(list) != 1 || list[0].(map[string]any)["body"] != "Deployed on Friday" {
		t.Fatalf("bob: %v", list)
	}
	// only channels you are in
	if _, list, _ := search(admin, "deploy"); len(list) != 2 {
		t.Fatalf("admin: %v", list)
	}
	if code, _, _ := search(bob, "!!!"); code != 400 {
		t.Fatalf("no words: %d", code)
	}

	for i := range 51 {
		send(t, srv, admin, general, fmt.Sprint("page ", i))
	}
	_, list, out := search(admin, "page")
	if len(list) != 50 || out["has_more"] != true || list[0].(map[string]any)["body"] != "page 50" {
		t.Fatalf("first page: %d %v", len(list), out["has_more"])
	}
	last := list[49].(map[string]any)["id"].(string)
	_, out = call(t, srv, "GET", "/api/search?q=page&before="+last, admin, nil)
	if rest := out["messages"].([]any); len(rest) != 1 || rest[0].(map[string]any)["body"] != "page 0" || out["has_more"] != false {
		t.Fatalf("second page: %v", out)
	}
	if code, _ := call(t, srv, "GET", "/api/search?q=page&before=x", admin, nil); code != 400 {
		t.Fatalf("bad before: %d", code)
	}
}
