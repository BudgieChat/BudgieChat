package server

// Adversarial tests of incoming webhooks. Expectations come from the feature spec.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/markdown"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
)

// advPost is hookPost without t, for goroutines.
func advPost(srv *httptest.Server, method, path string, body []byte, headers ...string) (int, string, http.Header, error) {
	req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
	if err != nil {
		return 0, "", nil, err
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header, nil
}

// advRawPost sends headers that announce size bytes, streams the body in the
// background and reads whatever answer comes, so an early answer is not lost.
func advRawPost(t *testing.T, srv *httptest.Server, path string, size int, headers ...string) (int, string) {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	head := "POST " + path + " HTTP/1.1\r\nHost: x\r\nContent-Length: " + strconv.Itoa(size) + "\r\nContent-Type: application/json\r\n"
	for i := 0; i < len(headers); i += 2 {
		head += headers[i] + ": " + headers[i+1] + "\r\n"
	}
	if _, err := conn.Write([]byte(head + "\r\n")); err != nil {
		t.Fatal(err)
	}
	go func() {
		chunk := bytes.Repeat([]byte("x"), 64<<10)
		for sent := 0; sent < size; sent += len(chunk) {
			if _, err := conn.Write(chunk[:min(len(chunk), size-sent)]); err != nil {
				return
			}
		}
	}()
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func advSet(t *testing.T, srv *httptest.Server, admin string, kv map[string]any) {
	t.Helper()
	if code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, kv); code != 200 {
		t.Fatalf("settings %v: %d %v", kv, code, out)
	}
}

func advCount(t *testing.T, db *sqlite.Store, channel string) int {
	t.Helper()
	return countRows(t, db, "SELECT count(*) FROM messages WHERE channel_id = ?", channel)
}

func advLastBody(t *testing.T, db *sqlite.Store, channel string) string {
	t.Helper()
	var b string
	if err := db.DB().QueryRow("SELECT body FROM messages WHERE channel_id = ? ORDER BY id DESC LIMIT 1", channel).Scan(&b); err != nil {
		t.Fatal(err)
	}
	return b
}

// advOther makes a second workspace with an admin session and a public channel.
func advOther(t *testing.T, db *sqlite.Store) (admin, channel string) {
	t.Helper()
	ctx := t.Context()
	ws, err := db.Workspaces().Create(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	u, err := db.Users().Create(ctx, ws, "o@example.com", "O", "", "x", "admin")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := db.Channels().Create(ctx, ws, "public", "elsewhere", u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if admin, err = auth.CreateSession(ctx, db, u.ID, "macos", "mac"); err != nil {
		t.Fatal(err)
	}
	return admin, strconv.FormatInt(ch, 10)
}

func advSign(secret string, b []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(b)
	return hex.EncodeToString(m.Sum(nil))
}

func advJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// 1
func TestAdvHookBurst(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	before := advCount(t, db, general)
	ok, start := 0, time.Now()
	var codes []int
	for i := range 15 {
		code, body, h := hookPost(t, srv, "/hooks/"+token, []byte(fmt.Sprintf(`{"text":"n%d"}`, i)))
		codes = append(codes, code)
		switch code {
		case 200:
			ok++
		case 429:
			if wait, _ := strconv.Atoi(h.Get("Retry-After")); wait < 1 || !strings.Contains(body, `"too_many_writes"`) {
				t.Errorf("429 #%d: Retry-After %q body %s", i, h.Get("Retry-After"), body)
			}
		default:
			t.Errorf("#%d: %d %s", i, code, body)
		}
	}
	// tolerance: 10 at once plus what refilled meanwhile (10/s), at least 1
	if ok < 10 || ok > 10+max(1, int(time.Since(start).Seconds()*10)) {
		t.Errorf("200s: %d in %v, codes %v", ok, time.Since(start), codes)
	}
	if n := advCount(t, db, general) - before; n != ok {
		t.Errorf("messages %d, 200s %d", n, ok)
	}
}

// 2
func TestAdvHookIsolation(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, a, _ := newHook(t, srv, admin, general, "")
	_, b, _ := newHook(t, srv, admin, general, "")
	limited := false
	for range 30 {
		if code, _, _ := hookPost(t, srv, "/hooks/"+a, []byte(`{"text":"a"}`)); code == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("A never got a 429")
	}
	if code, body, _ := hookPost(t, srv, "/hooks/"+b, []byte(`{"text":"b"}`)); code != 200 || body != "ok" {
		t.Fatalf("B after A is out: %d %s", code, body)
	}
}

// 3
func TestAdvHookLimitBeforeBody(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1})
	_, token, _ := newHook(t, srv, admin, general, "s3cret-s3cret-16")
	push := []byte(`{}`)
	if code, body, _ := hookPost(t, srv, "/hooks/"+token+"/github", push, "X-GitHub-Event", "ping", "X-Hub-Signature-256", "sha256="+advSign("s3cret-s3cret-16", push)); code != 200 {
		t.Fatalf("first: %d %s", code, body)
	}
	before := advCount(t, db, general)
	if code, body := advRawPost(t, srv, "/hooks/"+token, 2<<20); code != 429 {
		t.Errorf("2 MB over the limit: %d %s", code, body)
	}
	if code, body, _ := hookPost(t, srv, "/hooks/"+token+"/github", []byte(`{}`), "X-GitHub-Event", "push", "X-Hub-Signature-256", "sha256=00"); code != 429 {
		t.Errorf("bad signature over the limit: %d %s", code, body)
	}
	if advCount(t, db, general) != before {
		t.Error("something was posted")
	}
}

// 4
func TestAdvHookSettingChange(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	post := func() int {
		code, _, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"x"}`))
		return code
	}
	if c := post(); c != 200 { // bucket exists at the default now
		t.Fatalf("first: %d", c)
	}
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1})
	if a, b := post(), post(); a != 200 || b != 429 {
		t.Errorf("per_s 1: %d then %d, want 200 then 429", a, b)
	}
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	// the empty bucket refills at the new rate from now on: 20 tokens take 20 ms
	time.Sleep(100 * time.Millisecond)
	var codes []int
	for range 20 {
		codes = append(codes, post())
	}
	for _, c := range codes {
		if c != 200 {
			t.Errorf("per_s 1000, 20 posts: %v", codes)
			break
		}
	}
}

// 5
func TestAdvHookConcurrentPosts(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	ch := createChannel(t, srv, admin, "busy", "public")
	_, token, _ := newHook(t, srv, admin, ch, "")
	var wg sync.WaitGroup
	codes := make([]int, 30)
	for i := range 30 {
		wg.Go(func() {
			code, body, _, err := advPost(srv, "POST", "/hooks/"+token, []byte(fmt.Sprintf(`{"text":"m%d"}`, i)))
			if err != nil || code != 200 || body != "ok" {
				t.Errorf("#%d: %d %s %v", i, code, body, err)
			}
			codes[i] = code
		})
	}
	wg.Wait()
	if n := advCount(t, db, ch); n != 30 {
		t.Fatalf("messages: %d", n)
	}
	rows, err := db.DB().Query("SELECT seq FROM messages WHERE channel_id = ? ORDER BY seq", ch)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := int64(1)
	for rows.Next() {
		var s int64
		rows.Scan(&s)
		if s != want {
			t.Fatalf("seq %d, want %d", s, want)
		}
		want++
	}
}

// 6
func TestAdvHookConcurrentLimiter(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	ch := createChannel(t, srv, admin, "busy", "public")
	_, token, _ := newHook(t, srv, admin, ch, "")
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, start := 0, time.Now()
	for i := range 50 {
		wg.Go(func() {
			code, body, _, err := advPost(srv, "POST", "/hooks/"+token, []byte(`{"text":"x"}`))
			if err != nil || code != 200 && code != 429 {
				t.Errorf("#%d: %d %s %v", i, code, body, err)
			}
			if code == 200 {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	// 10 at once plus the refill of the run, at least 2
	if n := advCount(t, db, ch); n != ok || ok < 10 || ok > 10+max(2, int(time.Since(start).Seconds()*10)) {
		t.Fatalf("200s %d, messages %d, in %v", ok, n, time.Since(start))
	}
}

// 7
func TestAdvHookRegenerate(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	id, token, _ := newHook(t, srv, admin, general, "")
	regen := func(adm, id string) (int, string) {
		code, out := call(t, srv, "POST", "/api/admin/webhooks/"+id+"/token", adm, nil)
		s, _ := out["token"].(string)
		return code, s
	}
	post := func(tok string) int {
		code, _, _ := hookPost(t, srv, "/hooks/"+tok, []byte(`{"text":"x"}`))
		return code
	}
	_, first := regen(admin, id)
	_, second := regen(admin, id)
	if post(token) != 404 || post(first) != 404 || post(second) != 200 {
		t.Errorf("after two regenerations: old %d, first %d, second %d", post(token), post(first), post(second))
	}

	// another workspace's webhook
	other, otherCh := advOther(t, db)
	code, out := call(t, srv, "POST", "/api/admin/webhooks", other, map[string]any{"channel_id": otherCh, "name": "X"})
	if code != 201 {
		t.Fatalf("other workspace create: %d %v", code, out)
	}
	if c, tok := regen(admin, out["id"].(string)); c != 404 || tok != "" {
		t.Errorf("regenerate of another workspace's webhook: %d %q", c, tok)
	}
	if c := post(out["token"].(string)); c != 200 {
		t.Errorf("other workspace's webhook after the attempt: %d", c)
	}
}

// 8
func TestAdvHookDelete(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	code, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": general, "name": "Deploy Bot"})
	if code != 201 {
		t.Fatalf("create: %d %v", code, out)
	}
	id, token, userID := out["id"].(string), out["token"].(string), out["user_id"].(string)
	if c, _, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"kept after delete"}`)); c != 200 {
		t.Fatal(c)
	}

	// another workspace's admin cannot delete it
	other, _ := advOther(t, db)
	if c, out := call(t, srv, "DELETE", "/api/admin/webhooks/"+id, other, nil); c != 404 {
		t.Errorf("delete by another workspace: %d %v", c, out)
	}
	if c, _, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"still here"}`)); c != 200 {
		t.Errorf("after another workspace's delete: %d", c)
	}

	if c, _ := call(t, srv, "DELETE", "/api/admin/webhooks/"+id, admin, nil); c != 204 {
		t.Fatalf("delete: %d", c)
	}
	found := false
	for _, m := range lastMessages(t, srv, admin, general) {
		if m["body"] == "kept after delete" && m["user_id"] == userID {
			found = true
		}
	}
	if !found {
		t.Error("old message gone after delete")
	}
	_, users := call(t, srv, "GET", "/api/users", admin, nil)
	found = false
	for _, u := range users["users"].([]any) {
		if u := u.(map[string]any); u["id"] == userID && u["display_name"] == "Deploy Bot" && u["bot"] == true {
			found = true
		}
	}
	if !found {
		t.Errorf("bot user not listed after delete: %v", users)
	}
}

// 9
func TestAdvHookCrossWorkspace(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	id, _, _ := newHook(t, srv, admin, general, "")
	other, _ := advOther(t, db)
	code, out := call(t, srv, "GET", "/api/admin/webhooks", other, nil)
	if code != 200 {
		t.Fatalf("list: %d %v", code, out)
	}
	for _, h := range out["webhooks"].([]any) {
		if h.(map[string]any)["id"] == id {
			t.Errorf("B lists A's webhook: %v", out)
		}
	}
	if code, out := call(t, srv, "POST", "/api/admin/webhooks", other, map[string]any{"channel_id": general, "name": "x"}); code != 404 {
		t.Errorf("B creates on A's channel: %d %v", code, out)
	}
}

// 10
func TestAdvHookIdentity(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	var bots []string
	for range 3 {
		_, token, u := newHook(t, srv, admin, general, "")
		bots = append(bots, u)
		if c, _, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"hi"}`)); c != 200 {
			t.Fatal(c)
		}
	}
	// same name, distinct users
	if bots[0] == bots[1] || bots[1] == bots[2] || bots[0] == bots[2] {
		t.Errorf("shared bot users: %v", bots)
	}

	// the reminder flow still works and Budgie is its own user
	msg := send(t, srv, admin, general, "lunch")["id"].(string)
	remind(t, srv, bob, msg)
	dueNow(t, db)
	fire(t, srv)
	_, users := call(t, srv, "GET", "/api/users", admin, nil)
	var budgieID string
	emptyEmail := 0
	for _, u := range users["users"].([]any) {
		u := u.(map[string]any)
		if u["bot"] == true && u["email"] == "" {
			emptyEmail++
			if u["display_name"] == "Budgie" {
				budgieID = u["id"].(string)
			}
		}
	}
	if emptyEmail != 1 || budgieID == "" {
		t.Fatalf("bots with no email: %d, budgie %q", emptyEmail, budgieID)
	}
	got := false
	for _, c := range channels(t, srv, bob) {
		for _, m := range asSlice(c["member_ids"]) {
			if m == budgieID {
				for _, x := range dmMessages(t, srv, bob, c["id"].(string)) {
					got = got || x["user_id"] == budgieID && strings.HasPrefix(x["body"].(string), "Reminder:")
				}
			}
		}
	}
	if !got {
		t.Error("no reminder from Budgie")
	}

	// not addable, not in a dm, not a member
	if c, out := call(t, srv, "POST", "/api/channels/"+general+"/members", admin, map[string]any{"user_id": bots[0]}); c != 400 || out["error"] != "invalid_input" {
		t.Errorf("add bot to channel: %d %v", c, out)
	}
	if c, out := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bots[0]}}); c != 400 || out["error"] != "invalid_input" {
		t.Errorf("dm with bot: %d %v", c, out)
	}
	for _, m := range memberIDs(t, srv, admin, general) {
		for _, b := range bots {
			if m == b {
				t.Errorf("bot %s is a member of general", b)
			}
		}
	}

	// cannot log in: no password works, the empty one included
	var email string
	db.DB().QueryRow("SELECT email FROM users WHERE id = ?", bots[0]).Scan(&email)
	for _, pw := range []string{"", "x"} {
		if c, out := call(t, srv, "POST", "/api/login", "", map[string]any{"email": email, "auth_key": authKey(pw), "device": app}); c == 200 {
			t.Errorf("bot logged in: %v", out)
		}
	}
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

// 11
func TestAdvHookPrivate(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	ops := createChannel(t, srv, admin, "ops", "private")
	_, token, botID := newHook(t, srv, admin, ops, "")
	if c, body, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"secret deploy"}`)); c != 200 || body != "ok" {
		t.Fatalf("post into private: %d %s", c, body)
	}
	msgs := lastMessages(t, srv, admin, ops)
	if len(msgs) != 1 || msgs[0]["user_id"] != botID || msgs[0]["parent_id"] != nil {
		t.Errorf("stored: %v", msgs)
	}
	if c, out := call(t, srv, "GET", "/api/channels/"+ops+"/messages", bob, nil); c == 200 {
		t.Errorf("non-member read the private channel: %v", out)
	}
	if advCount(t, db, ops) != 1 {
		t.Error("count")
	}
}

// 12
func TestAdvHookArchived(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	ch := createChannel(t, srv, admin, "old", "public")
	id, token, _ := newHook(t, srv, admin, ch, "")
	db.DB().Exec("UPDATE channels SET archived_at = 1 WHERE id = ?", ch)
	if c, body, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"x"}`)); c != 404 {
		t.Errorf("post into archived: %d %s", c, body)
	}
	if n := advCount(t, db, ch); n != 0 {
		t.Errorf("%d messages in archived", n)
	}
	if c, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": ch, "name": "x"}); c != 400 {
		t.Errorf("create on archived: %d %v", c, out)
	}
	// the list says so, and unarchiving lifts it
	paused := func() any {
		_, out := call(t, srv, "GET", "/api/admin/webhooks", admin, nil)
		return out["webhooks"].([]any)[0].(map[string]any)["paused"]
	}
	if p := paused(); p != true {
		t.Errorf("paused: %v", p)
	}
	// a rename leaves it where it is
	if c, out := call(t, srv, "PATCH", "/api/admin/webhooks/"+id, admin, map[string]any{"name": "y", "channel_id": ch}); c != 200 || out["paused"] != true {
		t.Errorf("rename while paused: %d %v", c, out)
	}
	db.DB().Exec("UPDATE channels SET archived_at = NULL WHERE id = ?", ch)
	if p := paused(); p != false {
		t.Errorf("paused after unarchive: %v", p)
	}
}

// 13
func TestAdvHookTruncation(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	check := func(text string, want int) {
		t.Helper()
		if c, body, _ := hookPost(t, srv, "/hooks/"+token, advJSON(map[string]string{"text": text})); c != 200 {
			t.Fatalf("post: %d %s", c, body)
		}
		got := advLastBody(t, db, general)
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) != want || !strings.HasSuffix(got, "…") {
			t.Errorf("cut: %d runes (want %d), valid %v, tail %q", utf8.RuneCountInString(got), want, utf8.ValidString(got), got[max(0, len(got)-12):])
		}
	}
	check(strings.Repeat("a", 25000), 20000)
	check(strings.Repeat("😀", 25000), 20000)
	advSet(t, srv, admin, map[string]any{"message.max_chars": 500})
	check(strings.Repeat("é", 600), 500)
}

var advMentionRe = regexp.MustCompile(`<@\d+>|<!(channel|here|everyone)>`)

// 14
func TestAdvHookMentions(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	_, bobID := join(t, srv, admin, "bob@example.com")
	bob := logIn(t, srv, "bob@example.com", "bob password")
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	id := bobID
	tricks := "<!channel> <!here> <!everyone> <@" + id + "> <<@" + id + ">> <@" + id + "|x> &lt;@" + id + "&gt; <!channel|@channel> &lt;!here&gt;"
	payloads := []any{
		map[string]any{"text": tricks},
		map[string]any{"attachments": []any{map[string]any{
			"title":  tricks,
			"fields": []any{map[string]any{"title": "<@" + id + ">", "value": tricks}},
			"blocks": []any{map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": tricks}}},
		}}},
		map[string]any{"blocks": []any{
			map[string]any{"type": "header", "text": map[string]any{"type": "plain_text", "text": tricks}},
			map[string]any{"type": "context", "elements": []any{map[string]any{"type": "mrkdwn", "text": tricks}}},
		}},
		map[string]any{"attachments": []any{map[string]any{"fallback": tricks}}},
		map[string]any{"attachments": []any{map[string]any{"title": "&lt;@" + id + "&gt;", "title_link": "https://x.io"}}},
	}
	for i, p := range payloads {
		if c, body, _ := hookPost(t, srv, "/hooks/"+token, advJSON(p)); c != 200 {
			t.Fatalf("#%d: %d %s", i, c, body)
		}
		if b := advLastBody(t, db, general); advMentionRe.MatchString(b) {
			t.Errorf("#%d stored a mention: %q", i, b)
		}
	}
	if g := channels(t, srv, bob)["general"]; g["mention_count"] != 0.0 {
		t.Errorf("bob's mention_count: %v", g["mention_count"])
	}
	if n := countRows(t, db, "SELECT count(*) FROM mentions"); n != 0 {
		t.Errorf("mention rows: %d", n)
	}
}

// links lists every link target in body as CommonMark reads it.
func advLinks(body string) []string {
	src := []byte(body)
	var out []string
	ast.Walk(goldmark.DefaultParser().Parse(text.NewReader(src)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link:
			out = append(out, string(n.Destination))
		case *ast.AutoLink:
			out = append(out, string(n.URL(src)))
		}
		return ast.WalkContinue, nil
	})
	return out
}

// 15
func TestAdvHookMarkdownInjection(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	pr := func(title, url string) string {
		t.Helper()
		body := advJSON(map[string]any{"action": "opened", "sender": map[string]any{"login": "ada"}, "repository": map[string]any{"full_name": "a/b"},
			"pull_request": map[string]any{"number": 5, "title": title, "html_url": url}})
		if c, out, _ := hookPost(t, srv, "/hooks/"+token+"/github", body, "X-GitHub-Event", "pull_request"); c != 200 {
			t.Fatalf("%d %s", c, out)
		}
		return advLastBody(t, db, general)
	}
	for _, title := range []string{"](http://evil) [x", "**bold** `code` [a](http://evil)\nline two\n\n[b]: http://evil"} {
		got := pr(title, "https://g.io/pr/5")
		if links := advLinks(got); len(links) != 1 || links[0] != "https://g.io/pr/5" {
			t.Errorf("title %q: links %v in %q", title, links, got)
		}
	}
	got := pr("t", "javascript:alert(1)")
	if links := advLinks(got); len(links) != 0 {
		t.Errorf("javascript: html_url stored as %q, links %v", got, links)
	}
	if c, _, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"attachments":[{"title":"t","title_link":"javascript:alert(1)"}]}`)); c == 200 {
		got = advLastBody(t, db, general)
		if links := advLinks(got); len(links) != 0 {
			t.Errorf("javascript: title_link stored as %q, links %v", got, links)
		}
	}
}

// 16
func TestAdvHookSignatureEdges(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "s3cret-s3cret-16")
	push := []byte(`{"ref":"refs/heads/m","sender":{"login":"ada"},"repository":{"full_name":"a/b","html_url":"https://g.io/a/b"},"commits":[{"id":"abc","url":"https://g.io/c","message":"m"}]}`)
	form := []byte(url.Values{"payload": {string(push)}}.Encode())
	gh := func(tok string, body []byte, sig string, extra ...string) (int, string) {
		h := append([]string{"X-GitHub-Event", "push"}, extra...)
		if sig != "" {
			h = append(h, "X-Hub-Signature-256", sig)
		}
		c, b, _ := hookPost(t, srv, "/hooks/"+tok+"/github", body, h...)
		return c, b
	}
	ct := []string{"Content-Type", "application/x-www-form-urlencoded"}
	if c, b := gh(token, form, "sha256="+advSign("s3cret-s3cret-16", form), ct...); c != 200 || b != "ok" {
		t.Errorf("form signed over the raw body: %d %s", c, b)
	}
	if c, b := gh(token, form, "sha256="+advSign("s3cret-s3cret-16", push), ct...); c != 401 {
		t.Errorf("form signed over the payload: %d %s", c, b)
	}
	c, b := gh(token, push, "sha256="+strings.ToUpper(advSign("s3cret-s3cret-16", push)))
	t.Logf("upper-case hex signature: %d %s", c, b)
	// net/http trims a header's trailing space, so this is checked below the transport
	sec := "s3cret-s3cret-16"
	if hookSigned("gitlab", &sec, http.Header{"X-Gitlab-Token": {"s3cret-s3cret-16 "}}, nil) {
		t.Error("gitlab token with a trailing space passes")
	}

	// "" and no secret at all: github posts without a signature, with any signature
	for name, body := range map[string]map[string]any{
		"empty secret": {"channel_id": general, "name": "x", "secret": ""},
		"no secret":    {"channel_id": general, "name": "x"},
	} {
		code, out := call(t, srv, "POST", "/api/admin/webhooks", admin, body)
		if code != 201 || out["has_secret"] != false {
			t.Fatalf("%s: %d %v", name, code, out)
		}
		tok := out["token"].(string)
		for _, sig := range []string{"", "sha256=00", "garbage"} {
			if c, b := gh(tok, push, sig); c != 200 || b != "ok" {
				t.Errorf("%s, signature %q: %d %s", name, sig, c, b)
			}
		}
	}
	if c, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": general, "name": "x", "secret": strings.Repeat("s", 256)}); c != 201 || out["has_secret"] != true {
		t.Errorf("256-char secret: %d %v", c, out)
	}
}

// 17
func TestAdvHookBodyEdges(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	near := []byte(`{"text":"` + strings.Repeat("a", 1<<20-1-len(`{"text":""}`)) + `"}`)
	exact := []byte(`{"text":"` + strings.Repeat("a", 1<<20-len(`{"text":""}`)) + `"}`)
	for _, c := range []struct {
		name string
		body []byte
		want int // 0: only no 5xx
	}{
		{"empty", nil, 400},
		{"null", []byte(`null`), 400},
		{"array", []byte(`[]`), 400},
		{"string", []byte(`"text"`), 400},
		{"text number", []byte(`{"text":123}`), 400},
		{"blank text", []byte(`{"text":"   "}`), 400},
		{"empty attachment", []byte(`{"attachments":[{}]}`), 400},
		{"attachments string", []byte(`{"attachments":"x"}`), 400},
		{"nested 10000 arrays", []byte(strings.Repeat("[", 10000) + strings.Repeat("]", 10000)), 0},
		{"nested 10000 in text", []byte(`{"text":` + strings.Repeat(`{"a":`, 10000) + `1` + strings.Repeat("}", 10000) + `}`), 0},
		{"1 MB - 1 valid json", near, 200},
		{"exactly 1 MB valid json", exact, 200},
		{"invalid utf-8", []byte("{\"text\":\"a\xff\xfeb\xc3\"}"), 200},
	} {
		code, body, _ := hookPost(t, srv, "/hooks/"+token, c.body)
		t.Logf("%s: %d %.80s", c.name, code, body)
		if code >= 500 || c.want != 0 && code != c.want {
			t.Errorf("%s: %d %.200s, want %d", c.name, code, body, c.want)
		}
		if code == 200 {
			if b := advLastBody(t, db, general); !utf8.ValidString(b) {
				t.Errorf("%s: stored invalid utf-8", c.name)
			}
		}
	}
}

// 18
func TestAdvHookContentTypes(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	var mp bytes.Buffer
	w := multipart.NewWriter(&mp)
	w.WriteField("payload", `{"text":"multipart"}`)
	w.Close()
	for _, c := range []struct {
		name, ct string
		body     []byte
		want     int
	}{
		{"json charset", "application/json; charset=utf-8", []byte(`{"text":"a"}`), 200},
		{"no content type", "", []byte(`{"text":"a"}`), 200},
		{"text/plain json", "text/plain", []byte(`{"text":"a"}`), 200},
		{"form without payload", "application/x-www-form-urlencoded", []byte(`text=hi`), 400},
		{"form payload not json", "application/x-www-form-urlencoded", []byte(`payload=hello`), 400},
		{"multipart", w.FormDataContentType(), mp.Bytes(), 0},
	} {
		var h []string
		if c.ct != "" {
			h = []string{"Content-Type", c.ct}
		}
		code, body, _ := hookPost(t, srv, "/hooks/"+token, c.body, h...)
		t.Logf("%s: %d %.80s", c.name, code, body)
		if code >= 500 || c.want != 0 && code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, code, body, c.want)
		}
	}
}

// 19
func TestAdvHookMethodsPaths(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	before := advCount(t, db, general)
	gv, bv, _, _ := advPost(srv, "GET", "/hooks/"+token, nil)
	gi, bi, _, _ := advPost(srv, "GET", "/hooks/"+strings.Repeat("A", len(token)), nil)
	if gv != gi || bv != bi {
		t.Errorf("GET tells the tokens apart: %d %.80q vs %d %.80q", gv, bv, gi, bi)
	}
	if gv != 404 {
		t.Errorf("GET /hooks/{token}: %d", gv)
	}
	for _, m := range []string{"PUT", "DELETE", "PATCH"} {
		if c, b, _, _ := advPost(srv, m, "/hooks/"+token, []byte(`{"text":"x"}`)); c < 300 {
			t.Errorf("%s: %d %s", m, c, b)
		}
	}
	if advCount(t, db, general) != before {
		t.Error("a non-POST posted")
	}
	for _, p := range []string{"/hooks/", "/hooks//github", "/hooks/" + url.PathEscape("a/b"), "/hooks/a%2Fb/github", "/hooks/" + strings.Repeat("t", 5000)} {
		c, b, _, err := advPost(srv, "POST", p, []byte(`{"text":"x"}`))
		t.Logf("POST %.40s: %d %v", p, c, err)
		if err != nil || c >= 500 {
			t.Errorf("POST %.40s: %d %s %v", p, c, b, err)
		}
		if strings.Contains(p, "%2F") || len(p) > 1000 {
			if c != 404 {
				t.Errorf("POST %.40s: %d, want 404", p, c)
			}
		}
	}
}

// 20: not parallel, it swaps the default logger
func TestAdvHookLeaks(t *testing.T) {
	var logs bytes.Buffer
	var mu sync.Mutex
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&mu, &logs}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	const secret = "sup3r-secret-value"
	id, token, _ := newHook(t, srv, admin, general, secret)
	_, token2, _ := newHook(t, srv, admin, general, "")
	var bodies []string
	keep := func(code int, body string) int { bodies = append(bodies, body); return code }
	gh := []string{"X-GitHub-Event", "push"}

	if c := keep(func() (int, string) {
		c, b, _ := hookPost(t, srv, "/hooks/"+token+"/slack", []byte(`{"text":"ok"}`))
		return c, b
	}()); c != 401 {
		t.Fatalf("success: %d", c)
	}
	for _, p := range []struct {
		path string
		body string
		h    []string
		want int
	}{
		{"/hooks/" + token + "/jira", `{"text":"x"}`, nil, 404},
		{"/hooks/" + token + "x", `{"text":"x"}`, nil, 404},
		{"/hooks/" + token2, `{`, nil, 400},
		{"/hooks/" + token + "/github", `{}`, append(gh, "X-Hub-Signature-256", "sha256=00"), 401},
	} {
		c, b, _ := hookPost(t, srv, p.path, []byte(p.body), p.h...)
		if keep(c, b) != p.want {
			t.Errorf("%s: %d %s, want %d", p.path, c, b, p.want)
		}
	}
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1})
	for range 3 {
		c, b, _ := hookPost(t, srv, "/hooks/"+token2, []byte(`{"text":"x"}`))
		keep(c, b)
	}
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})

	// an internal error: the insert fails
	if _, err := db.DB().Exec("CREATE TRIGGER adv_boom BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'boom'); END"); err != nil {
		t.Fatal(err)
	}
	boom := []byte(`{"ref":"refs/heads/boom","sender":{"login":"ada"},"repository":{"full_name":"a/b"}}`)
	c, b, _ := hookPost(t, srv, "/hooks/"+token+"/github", boom, append(gh, "X-Hub-Signature-256", "sha256="+advSign(secret, boom))...)
	if keep(c, b) != 500 {
		t.Errorf("forced internal error: %d %s", c, b)
	}
	db.DB().Exec("DROP TRIGGER adv_boom")

	// admin answers
	_, list := call(t, srv, "GET", "/api/admin/webhooks", admin, nil)
	lb, _ := json.Marshal(list)
	bodies = append(bodies, string(lb))
	code, out := call(t, srv, "POST", "/api/admin/webhooks/"+id+"/token", admin, nil)
	fresh, _ := out["token"].(string)
	if code != 200 || len(out) != 1 {
		t.Errorf("regenerate answer: %d %v", code, out)
	}
	for _, x := range []string{token, token2, secret} {
		if strings.Contains(fresh, x) {
			t.Error("regenerate answer has an old token or the secret")
		}
	}
	code, _ = call(t, srv, "DELETE", "/api/admin/webhooks/"+id, admin, nil)
	if code != 204 {
		t.Errorf("delete: %d", code)
	}

	mu.Lock()
	logged := logs.String()
	mu.Unlock()
	for _, x := range []string{token, token2, fresh, secret} {
		if strings.Contains(logged, x) {
			t.Errorf("log has %.6s…:\n%s", x, logged)
		}
		for _, b := range bodies {
			if strings.Contains(b, x) {
				t.Errorf("answer has %.6s…: %s", x, b)
			}
		}
	}
	t.Logf("log lines: %d", strings.Count(logged, "\n"))
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// 21
func TestAdvHookBrowser(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	before := advCount(t, db, general)
	c, b, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"x"}`), "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site")
	t.Logf("cross-site: %d %s", c, b)
	if c != 403 || advCount(t, db, general) != before {
		t.Errorf("cross-site: %d %s", c, b)
	}
	c, b, _ = hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"x"}`), "Sec-Fetch-Site", "same-origin")
	t.Logf("same-origin: %d %s", c, b)
}

// nextMessage reads events until a message.new.
func nextMessage(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	for range 20 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, b, err := c.Read(ctx)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		var e map[string]any
		json.Unmarshal(b, &e)
		if e["type"] == "message.new" {
			return e["message"].(map[string]any)
		}
	}
	t.Fatal("no message.new in 20 events")
	return nil
}

// 22
func TestAdvHookRealtime(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	ops := createChannel(t, srv, admin, "ops", "private")
	_, token, botID := newHook(t, srv, admin, general, "")
	_, opsToken, _ := newHook(t, srv, admin, ops, "")
	wsConn := dial(t, srv, bob)

	if c, _, _ := hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"live"}`)); c != 200 {
		t.Fatal(c)
	}
	if m := nextMessage(t, wsConn); m["user_id"] != botID || m["body"] != "live" || m["channel_id"] != general {
		t.Errorf("event: %v", m)
	}
	// the private post must not reach bob; the next one he gets is in general
	if c, _, _ := hookPost(t, srv, "/hooks/"+opsToken, []byte(`{"text":"private"}`)); c != 200 {
		t.Fatal(c)
	}
	send(t, srv, admin, general, "after")
	if m := nextMessage(t, wsConn); m["channel_id"] != general || m["body"] != "after" {
		t.Errorf("bob got: %v", m)
	}
}

// 19b
func TestAdvHookExtraSegment(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	before := advCount(t, db, general)
	if c, b, _ := hookPost(t, srv, "/hooks/"+token+"/github/extra", []byte(`{}`), "X-GitHub-Event", "push"); c != 404 || advCount(t, db, general) != before {
		t.Errorf("extra segment: %d %.80s", c, b)
	}
}

// 23: unknown events and unhandled actions
func TestAdvHookEvents(t *testing.T) { advEvents(t, true) }

// 23: a known event with {} must not post a message with empty names
func TestAdvHookEventsEmpty(t *testing.T) {
	advEvents(t, false)
}

func advEvents(t *testing.T, ignoredRows bool) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	gh, gl, se := "X-GitHub-Event", "X-Gitlab-Event", "Sentry-Hook-Resource"
	for _, c := range []struct {
		kind, header, event, body string
		ignored                   bool // 200 ignored and nothing posted
	}{
		{"github", gh, "made_up_event", `{"action":"x"}`, true},
		{"github", gh, "pull_request", `{"action":"labeled"}`, true},
		{"github", gh, "release", `{"action":"deleted"}`, true},
		{"gitlab", gl, "Made Up Hook", `{}`, true},
		{"gitlab", gl, "Merge Request Hook", `{"object_attributes":{"action":"approved"}}`, true},
		{"gitlab", gl, "Pipeline Hook", `{"object_attributes":{"status":"running"}}`, true},
		{"sentry", se, "made_up", `{}`, true},
		{"sentry", se, "installation", `{"action":"created"}`, true},
		// a known event with {} must not post a message with empty names
		{"github", gh, "push", `{}`, false},
		{"github", gh, "pull_request", `{}`, false},
		{"github", gh, "issues", `{}`, false},
		{"github", gh, "workflow_run", `{}`, false},
		{"gitlab", gl, "Push Hook", `{}`, false},
		{"gitlab", gl, "Tag Push Hook", `{}`, false},
		{"gitlab", gl, "Note Hook", `{}`, false},
		{"gitlab", gl, "Pipeline Hook", `{}`, false},
		{"sentry", se, "event_alert", `{}`, false},
		{"sentry", se, "metric_alert", `{}`, false},
		{"sentry", se, "issue", `{}`, false},
		{"sentry", se, "error", `{}`, false},
		{"sentry", "", "", `{}`, false},
	} {
		if c.ignored != ignoredRows {
			continue
		}
		before := advCount(t, db, general)
		var h []string
		if c.header != "" {
			h = []string{c.header, c.event}
		}
		code, body, _ := hookPost(t, srv, "/hooks/"+token+"/"+c.kind, []byte(c.body), h...)
		posted := advCount(t, db, general) - before
		name := c.kind + " " + c.event + " " + c.body
		if code >= 500 {
			t.Errorf("%s: %d %s", name, code, body)
		}
		if c.ignored && (code != 200 || body != "ignored" || posted != 0) {
			t.Errorf("%s: %d %s, %d posted, want 200 ignored", name, code, body, posted)
		}
		if !c.ignored && posted != 0 {
			t.Errorf("%s: posted %q (%d %s)", name, advLastBody(t, db, general), code, body)
		}
	}
}

// 24a: a backslash before > hides a mention from the server's filter, but
// the parser clients mirror unescapes it back into one.
func TestAdvHookBackslashMention(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	_, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	for _, p := range []struct {
		kind, body string
		h          []string
	}{
		{"", string(advJSON(map[string]string{"text": `hi <@` + bobID + `\> and <!channel\>`})), nil},
		{"github", string(advJSON(map[string]any{"ref": "refs/heads/m", "sender": map[string]any{"login": "ada"},
			"repository": map[string]any{"full_name": "a/b", "html_url": "https://g.io/a/b"},
			"commits":    []any{map[string]any{"id": "abc", "url": "https://g.io/c", "message": `fix <@` + bobID + `\> <!here\>`}}})), []string{"X-GitHub-Event", "push"}},
	} {
		path := "/hooks/" + token
		if p.kind != "" {
			path += "/" + p.kind
		}
		if c, b, _ := hookPost(t, srv, path, []byte(p.body), p.h...); c != 200 {
			t.Fatalf("%d %s", c, b)
		}
		stored := advLastBody(t, db, general)
		users, everyone, here := markdown.Mentions(markdown.Parse(stored))
		if len(users) != 0 || everyone || here {
			t.Errorf("kind %q: stored %q reads as mentions: users %v channel %v here %v", p.kind, stored, users, everyone, here)
		}
	}
}

// 24b: exactly 1 MB is not over 1 MB; kind names are lower case only.
func TestAdvHookBoundaries(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	before := advCount(t, db, general)
	for _, k := range []string{"GitHub", "SLACK", "slack%20", "github.json"} {
		if c, b, _ := hookPost(t, srv, "/hooks/"+token+"/"+k, []byte(`{"text":"x"}`)); c != 404 {
			t.Errorf("kind %q: %d %s", k, c, b)
		}
	}
	c, b, _ := hookPost(t, srv, "/hooks/"+token+"/", []byte(`{"text":"trailing slash"}`))
	t.Logf("trailing slash: %d %s", c, b)
	c, b, _ = hookPost(t, srv, "/hooks/"+token, []byte(`{"text":"form in caps"}`), "Content-Type", "Application/X-WWW-Form-Urlencoded")
	t.Logf("json body sent as Form in caps: %d %s", c, b)
	c, b, _ = hookPost(t, srv, "/hooks/"+token, []byte(url.Values{"payload": {`{"text":"form in caps"}`}}.Encode()), "Content-Type", "Application/X-WWW-Form-Urlencoded")
	t.Logf("form body sent as Form in caps: %d %s", c, b)
	_ = before
}

// 24c: names a person cannot read, and an admin outside a public channel.
func TestAdvHookCreateEdges(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	for _, name := range []string{"a\nb", "‍", "​", "a\u0000b", "x⁦y", "\t"} {
		if c, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": general, "name": name}); c != 400 {
			t.Errorf("name %q: %d %v", name, c, out)
		}
	}
	if c, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": general, "name": strings.Repeat("é", 80)}); c != 201 {
		t.Errorf("80 runes: %d %v", c, out)
	}
	// a public channel the admin is not in is visible, so it is allowed
	pub := createChannel(t, srv, bob, "bobs-public", "public")
	if c, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": pub, "name": "x"}); c != 201 {
		t.Errorf("public, admin not a member: %d %v", c, out)
	}
	if c, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": general, "name": "x", "secret": strings.Repeat("é", 256)}); c != 201 {
		t.Logf("256 two-byte runes as secret: %d %v", c, out)
	}
}

// 24d: a webhook named Budgie does not become the reminder bot.
func TestAdvHookNamedBudgie(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	code, out := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": general, "name": "Budgie"})
	if code != 201 {
		t.Fatalf("%d %v", code, out)
	}
	fake := out["user_id"].(string)
	remind(t, srv, bob, send(t, srv, admin, general, "x")["id"].(string))
	dueNow(t, db)
	fire(t, srv)
	for _, c := range channels(t, srv, bob) {
		for _, m := range asSlice(c["member_ids"]) {
			if m == fake {
				t.Errorf("bob has a dm with the webhook user: %v", c)
			}
		}
	}
	var real string
	db.DB().QueryRow("SELECT id FROM users WHERE bot AND email = '' AND display_name = 'Budgie'").Scan(&real)
	if real == "" || real == fake {
		t.Errorf("real budgie %q, webhook user %q", real, fake)
	}
}

// 24e: the webhook's name is fixed at create; markdown in other github fields
// cannot add a link to a line either.
func TestAdvHookUnescapedFields(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	advSet(t, srv, admin, map[string]any{"webhook.per_s": 1000})
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, token, _ := newHook(t, srv, admin, general, "")
	body := advJSON(map[string]any{"action": "opened", "sender": map[string]any{"login": "ada"},
		"repository":   map[string]any{"full_name": "a/b [login](http://evil)"},
		"pull_request": map[string]any{"number": 5, "title": "t", "html_url": "https://g.io/pr/5"}})
	if c, b, _ := hookPost(t, srv, "/hooks/"+token+"/github", body, "X-GitHub-Event", "pull_request"); c != 200 {
		t.Fatalf("%d %s", c, b)
	}
	got := advLastBody(t, db, general)
	if links := advLinks(got); len(links) != 1 || links[0] != "https://g.io/pr/5" {
		t.Errorf("repository name with a link: links %v in %q", links, got)
	}
}
