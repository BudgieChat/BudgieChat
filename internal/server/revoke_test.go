package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/push"
	"github.com/budgiechat/budgiechat/store"
)

// hold sends the headers and returns once the server says "100 Continue": auth
// passed and the handler is reading the body. finish sends the body and gives the status.
func hold(t *testing.T, srv *httptest.Server, method, path, token string, body any) (finish func() int) {
	t.Helper()
	b, _ := json.Marshal(body)
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	fmt.Fprintf(c, "%s %s HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\n"+
		"Content-Length: %d\r\nExpect: 100-continue\r\n\r\n", method, path, token, len(b))
	r := bufio.NewReader(c)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := r.ReadString('\n')
	if err != nil || !strings.Contains(line, "100 Continue") {
		t.Fatalf("no 100 continue: %q %v", line, err)
	}
	r.ReadString('\n') // the empty line after the continue
	return func() int {
		c.Write(b)
		resp, err := http.ReadResponse(r, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
}

// A revoked admin cannot let someone in with an admin invite held open.
func TestHeldWriteAfterRevoke(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	code, out := accept(t, srv, invite(t, srv, admin, "admin"), "eve@example.com", "eve password")
	if code != 201 {
		t.Fatalf("accept: %d %v", code, out)
	}
	eve, eveID := out["token"].(string), out["user"].(map[string]any)["id"].(string)

	finish := hold(t, srv, "POST", "/api/invites", eve, map[string]any{"role": "admin", "email": "mallory@example.com"})
	patch := hold(t, srv, "PATCH", "/api/admin/settings", eve, map[string]any{"message.max_chars": 600})
	if code, _ := call(t, srv, "POST", "/api/users/"+eveID+"/deactivate", admin, nil); code != 204 {
		t.Fatalf("deactivate: %d", code)
	}
	if code := finish(); code != 401 {
		t.Fatalf("held admin invite after deactivation: %d", code)
	}
	if code := patch(); code != 401 {
		t.Fatalf("held settings patch after deactivation: %d", code)
	}

	// a member's send held over a deactivation is not written
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	finish = hold(t, srv, "POST", "/api/channels/"+general+"/messages", bob, map[string]any{"client_id": clientID(), "body": "after"})
	if code, _ := call(t, srv, "POST", "/api/users/"+bobID+"/deactivate", admin, nil); code != 204 {
		t.Fatalf("deactivate bob: %d", code)
	}
	if code := finish(); code != 401 {
		t.Fatalf("held send after deactivation: %d", code)
	}
	if _, out := call(t, srv, "GET", "/api/channels/"+general+"/messages", admin, nil); len(out["messages"].([]any)) != 0 {
		t.Fatalf("message written: %v", out)
	}
}

// slowLogin runs hook once, right after Login's first read: as if a reset or a
// deactivation committed between the check and the session.
type slowLogin struct {
	store.Store
	hook *func()
}

func (s slowLogin) Users() store.UserStore { return slowUsers{s.Store.Users(), s.hook} }

type slowUsers struct {
	store.UserStore
	hook *func()
}

func (u slowUsers) Login(ctx context.Context, email string) (model.Login, error) {
	l, err := u.UserStore.Login(ctx, email)
	if f := *u.hook; f != nil {
		*u.hook = nil
		f()
	}
	return l, err
}

func TestLoginRacingRevoke(t *testing.T) {
	t.Parallel()
	db := testdb.New(t)
	st, err := settings.Load(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(db, func(ws int64) int { return settings.Get[int](st, ws, "auth.session_idle_days") })
	var hook func()
	srv := httptest.NewServer(New(Deps{Store: slowLogin{db, &hook}, Settings: st, Auth: a, Hub: realtime.NewHub(nil, nil),
		Disk: file.Disk{Dir: t.TempDir()}, Push: push.Log{}, SetupCode: setupCode}))
	t.Cleanup(srv.Close)
	admin := setup(t, srv)
	_, bobID := join(t, srv, admin, "bob@example.com")
	login := map[string]any{"email": "bob@example.com", "auth_key": authKey("bob password"), "device": app}

	hook = func() {
		call(t, srv, "POST", "/api/reset/"+resetLink(t, srv, admin, bobID), "", map[string]any{
			"auth_key": authKey("new admin pw"), "salt": testSalt, "key": testKey, "device": app})
	}
	if code, out := call(t, srv, "POST", "/api/login", "", login); code != 401 {
		t.Fatalf("login racing a reset: %d %v", code, out)
	}
	hook = func() { call(t, srv, "POST", "/api/users/"+bobID+"/deactivate", admin, nil) }
	login["auth_key"] = authKey("new admin pw")
	if code, out := call(t, srv, "POST", "/api/login", "", login); code != 401 {
		t.Fatalf("login racing a deactivation: %d %v", code, out)
	}
}

// A deactivated admin's links stay dead when the account comes back as admin.
func TestReactivatedAdminsOldInvites(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	code, out := accept(t, srv, invite(t, srv, admin, "admin"), "eve@example.com", "eve password")
	if code != 201 {
		t.Fatalf("accept: %d %v", code, out)
	}
	eve, eveID := out["token"].(string), out["user"].(map[string]any)["id"].(string)
	link := invite(t, srv, eve, "admin")
	if code, _ := call(t, srv, "POST", "/api/users/"+eveID+"/deactivate", admin, nil); code != 204 {
		t.Fatalf("deactivate: %d", code)
	}
	back := inviteWith(t, srv, admin, map[string]any{"role": "admin", "email": "eve@example.com"})
	if code, out := accept(t, srv, back, "eve@example.com", "eve password 2"); code != 201 {
		t.Fatalf("come back: %d %v", code, out)
	}
	if code, out := accept(t, srv, link, "mallory@example.com", "mallory password"); code != 404 {
		t.Fatalf("old link after reactivation: %d %v", code, out)
	}
}

// A removed member cannot add themselves back, even racing the removal.
func TestRemovedMemberCannotRaceBack(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"write.burst": 1000, "write.per_min": 6000}) // many writes in a row
	bob, bobID := join(t, srv, admin, "bob@example.com")
	secret := createChannel(t, srv, admin, "secret", "private")
	for range 10 {
		if code, _ := call(t, srv, "POST", "/api/channels/"+secret+"/members", admin, map[string]any{"user_id": bobID}); code != 204 {
			t.Fatalf("add bob: %d", code)
		}
		var wg sync.WaitGroup
		stop := make(chan struct{})
		for range 4 {
			wg.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
						call(t, srv, "POST", "/api/channels/"+secret+"/members", bob, map[string]any{"user_id": bobID})
					}
				}
			})
		}
		time.Sleep(5 * time.Millisecond)
		code, _ := call(t, srv, "DELETE", "/api/channels/"+secret+"/members/"+bobID, admin, nil)
		time.Sleep(10 * time.Millisecond)
		close(stop)
		wg.Wait()
		if code != 204 {
			t.Fatalf("remove: %d", code)
		}
		if ids := memberIDs(t, srv, admin, secret); len(ids) != 1 {
			t.Fatalf("bob is back after removal: %v", ids)
		}
	}
}

// A removed member: a client_id retry gets 404, and the thread is not followed again.
func TestRemovedMemberReplayAndFollow(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	secret := createChannel(t, srv, admin, "secret", "private")
	call(t, srv, "POST", "/api/channels/"+secret+"/members", admin, map[string]any{"user_id": bobID})
	id := clientID()
	code, root := call(t, srv, "POST", "/api/channels/"+secret+"/messages", bob, map[string]any{"client_id": id, "body": "hi"})
	if code != 201 {
		t.Fatalf("send: %d %v", code, root)
	}
	if code, _ := call(t, srv, "DELETE", "/api/channels/"+secret+"/members/"+bobID, admin, nil); code != 204 {
		t.Fatalf("remove: %d", code)
	}
	code, out := call(t, srv, "POST", "/api/channels/"+secret+"/messages", admin,
		map[string]any{"client_id": clientID(), "body": "reply", "parent_id": root["id"]})
	if code != 201 {
		t.Fatalf("reply: %d %v", code, out)
	}

	general := channels(t, srv, admin)["general"]["id"].(string)
	for _, ch := range []string{secret, general} {
		if code, out := call(t, srv, "POST", "/api/channels/"+ch+"/messages", bob, map[string]any{"client_id": id, "body": "x"}); code < 400 {
			t.Fatalf("replay via %s: %d %v", ch, code, out)
		}
	}
	var n int
	db.DB().QueryRow("SELECT count(*) FROM thread_follows WHERE user_id = ?", bobID).Scan(&n)
	if n != 0 {
		t.Fatalf("removed author follows the thread again")
	}
	// a follow row left over does not help either
	db.DB().Exec("INSERT INTO thread_follows (root_id, user_id, unread) VALUES (?, ?, 1)", root["id"], bobID)
	call(t, srv, "POST", "/api/threads/"+root["id"].(string)+"/read", bob, map[string]any{"message_id": "9223372036854775807"})
	var last int64
	db.DB().QueryRow("SELECT last_read_id FROM thread_follows WHERE user_id = ?", bobID).Scan(&last)
	if last != 0 {
		t.Fatalf("read a thread of a channel bob left: %d", last)
	}
}

// An email-bound invite compares emails the way the store does, ASCII case only.
func TestInviteEmailFold(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	link := inviteWith(t, srv, admin, map[string]any{"email": "kim@example.com"})
	if code, out := accept(t, srv, link, "Kim@example.com", "kim password"); code == 201 {
		t.Fatalf("kelvin sign passed: %v", out)
	}
	if code, out := accept(t, srv, link, "KIM@example.com", "kim password"); code != 201 {
		t.Fatalf("other ascii case: %d %v", code, out)
	}
}

// A reset that races a login with the old password and a password change ends
// with exactly one new password (a change that commits first drops the link),
// the old one never works again, and no session made with it survives.
func TestResetRaces(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	for i := range 8 {
		email := fmt.Sprintf("r%d@example.com", i)
		code, out := accept(t, srv, invite(t, srv, admin, ""), email, "bob password")
		if code != 201 {
			t.Fatalf("accept: %d %v", code, out)
		}
		bob, bobID := out["token"].(string), out["user"].(map[string]any)["id"].(string)
		_, keys := call(t, srv, "POST", "/api/me/keys", bob, map[string]any{"auth_key": authKey("bob password")})
		kid := keys["keys"].([]any)[0].(map[string]any)["kid"].(string)
		link := resetLink(t, srv, admin, bobID)

		var wg sync.WaitGroup
		var raced string // a session from the racing login, if it got one
		wg.Go(func() {
			if code, out := call(t, srv, "POST", "/api/login", "", map[string]any{
				"email": email, "auth_key": authKey("bob password"), "device": app}); code == 200 {
				raced = out["token"].(string)
			}
		})
		wg.Go(func() {
			call(t, srv, "POST", "/api/me/password", bob, map[string]any{"old_auth_key": authKey("bob password"),
				"auth_key": authKey("bob changed"), "salt": b64(16), "locked": map[string]any{kid: b64(136)}})
		})
		wg.Go(func() {
			call(t, srv, "POST", "/api/reset/"+link, "", map[string]any{
				"auth_key": authKey("bob reset"), "salt": testSalt, "key": testKey, "device": app})
		})
		wg.Wait()

		works := func(pw string) bool {
			code, _ := call(t, srv, "POST", "/api/login", "", map[string]any{"email": email, "auth_key": authKey(pw), "device": app})
			return code == 200
		}
		reset, changed := works("bob reset"), works("bob changed")
		if reset == changed || works("bob password") {
			t.Fatalf("round %d: reset %v, changed %v, old %v", i, reset, changed, works("bob password"))
		}
		// the change keeps the session it was made from; a reset keeps none
		alive := func(token string) bool {
			code, _ := call(t, srv, "GET", "/api/me", token, nil)
			return code == 200
		}
		if raced != "" && alive(raced) || reset && alive(bob) {
			t.Fatalf("round %d: a session from before survived", i)
		}
	}
}

// onceTx runs an armed hook once, at the start of the next transaction: after
// a handler's checks and before its write.
type onceTx struct {
	store.Store
	hook atomic.Pointer[func()]
}

func (s *onceTx) Tx(ctx context.Context, f func(store.Store) error) error {
	if h := s.hook.Swap(nil); h != nil {
		(*h)()
	}
	return s.Store.Tx(ctx, f)
}

func (s *onceTx) arm(f func()) { s.hook.Store(&f) }

// onceLookup runs an armed hook once, right after the next session lookup.
type onceLookup struct {
	store.Store
	hook *atomic.Pointer[func()]
}

func (s onceLookup) Sessions() store.SessionStore { return hookedSessions{s.Store.Sessions(), s.hook} }

type hookedSessions struct {
	store.SessionStore
	hook *atomic.Pointer[func()]
}

func (s hookedSessions) Lookup(ctx context.Context, hash []byte) (model.Session, time.Time, error) {
	se, seen, err := s.SessionStore.Lookup(ctx, hash)
	if h := s.hook.Swap(nil); h != nil {
		(*h)()
	}
	return se, seen, err
}

// A removal or a delete that lands between a write's checks and its
// transaction turns the write away.
func TestWriteChecksAgainInside(t *testing.T) {
	t.Parallel()
	raw := testdb.New(t)
	ot := &onceTx{Store: raw}
	st, err := settings.Load(context.Background(), auth.Guard(ot))
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(raw, func(int64) int { return 30 })
	hub := realtime.NewHub(a.Seen, func(int64) time.Duration { return time.Minute })
	srv := httptest.NewServer(New(Deps{Store: ot, Settings: st, Auth: a, Hub: hub, Disk: file.Disk{Dir: t.TempDir()}, Push: push.Log{},
		License: license.New(auth.Guard(ot), nil, hub), SetupCode: setupCode}))
	t.Cleanup(srv.Close)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	secret := createChannel(t, srv, admin, "secret", "private")
	addBob := func() {
		if code, _ := call(t, srv, "POST", "/api/channels/"+secret+"/members", admin, map[string]any{"user_id": bobID}); code != 204 {
			t.Fatalf("add bob: %d", code)
		}
	}
	removeBob := func() {
		var ch, user int64
		fmt.Sscan(secret, &ch)
		fmt.Sscan(bobID, &user)
		if err := raw.Channels().RemoveMember(context.Background(), ch, user); err != nil {
			t.Error(err)
		}
	}
	addBob()

	ot.arm(removeBob)
	if code, out := call(t, srv, "POST", "/api/channels/"+secret+"/messages", bob, map[string]any{"client_id": clientID(), "body": "late"}); code != 404 {
		t.Fatalf("send while removed: %d %v", code, out)
	}
	if _, out := call(t, srv, "GET", "/api/channels/"+secret+"/messages", admin, nil); len(out["messages"].([]any)) != 0 {
		t.Fatalf("message written: %v", out)
	}

	addBob()
	mine := send(t, srv, bob, secret, "first")["id"].(string)
	ot.arm(removeBob)
	if code, out := call(t, srv, "PATCH", "/api/messages/"+mine, bob, map[string]any{"body": "edited"}); code != 403 || out["error"] != "not_a_member" {
		t.Fatalf("edit while removed: %d %v", code, out)
	}
	if _, out := call(t, srv, "GET", "/api/messages/"+mine, admin, nil); out["message"].(map[string]any)["body"] != "first" {
		t.Fatalf("message edited: %v", out)
	}

	addBob()
	gone := send(t, srv, admin, secret, "soon gone")["id"].(string)
	ot.arm(func() {
		var id int64
		fmt.Sscan(gone, &id)
		if _, err := raw.Messages().Delete(context.Background(), id); err != nil {
			t.Error(err)
		}
	})
	if code, _ := call(t, srv, "PUT", "/api/messages/"+gone+"/reactions/x", bob, nil); code != 404 {
		t.Fatalf("react on a message deleted meanwhile: %d", code)
	}
	var n int
	raw.DB().QueryRow("SELECT count(*) FROM reactions").Scan(&n)
	if n != 0 {
		t.Fatalf("reactions on a deleted message: %d", n)
	}
}

// A role that changes while a write waits for its body ends the request.
func TestHeldWriteAfterRoleChange(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	code, out := accept(t, srv, invite(t, srv, admin, "admin"), "eve@example.com", "eve password")
	if code != 201 {
		t.Fatalf("accept: %d %v", code, out)
	}
	eve, eveID := out["token"].(string), out["user"].(map[string]any)["id"].(string)
	finish := hold(t, srv, "POST", "/api/invites", eve, map[string]any{"role": "admin"})
	if _, err := db.DB().Exec("UPDATE users SET role = 'member' WHERE id = ?", eveID); err != nil {
		t.Fatal(err)
	}
	if code := finish(); code != 401 {
		t.Fatalf("held admin invite after the role change: %d", code)
	}
	_, list := call(t, srv, "GET", "/api/invites", admin, nil)
	if invites := list["invites"].([]any); len(invites) != 0 {
		t.Fatalf("invite made: %v", invites)
	}
}

// A session that ends while its socket connects gets the socket closed.
func TestSocketOfSessionEndedWhileConnecting(t *testing.T) {
	t.Parallel()
	raw := testdb.New(t)
	hook := &atomic.Pointer[func()]{}
	ol := onceLookup{raw, hook}
	st, err := settings.Load(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(ol, func(int64) int { return 30 })
	hub := realtime.NewHub(a.Seen, func(int64) time.Duration { return time.Minute })
	srv := httptest.NewServer(New(Deps{Store: raw, Settings: st, Auth: a, Hub: hub, Disk: file.Disk{Dir: t.TempDir()}, Push: push.Log{},
		License: license.New(auth.Guard(raw), nil, hub), SetupCode: setupCode}))
	t.Cleanup(srv.Close)
	admin := setup(t, srv)
	other := logIn(t, srv, "ada@example.com", "correct horse")

	// the socket passed the door; the logout lands before it is registered
	end := func() {
		if code, _ := call(t, srv, "POST", "/api/logout", other, nil); code != 204 {
			t.Errorf("logout: %d", code)
		}
	}
	hook.Store(&end)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + other}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if got := closeCode(t, c); got != 4001 {
		t.Fatalf("closed with %d, want 4001", got)
	}
	// the other session still connects
	dial(t, srv, admin)
}
