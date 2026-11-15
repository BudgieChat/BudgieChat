package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

// recoveryServer is the open source build, with no license, behind the calls
// the key recovery tests make.
type recoveryServer struct {
	t   *testing.T
	srv *httptest.Server
}

func newRecoveryServer(t *testing.T) recoveryServer {
	srv, _ := newServer(t)
	return recoveryServer{t, srv}
}

func (s recoveryServer) Call(method, path, token string, body any) (int, map[string]any) {
	s.t.Helper()
	return call(s.t, s.srv, method, path, token, body)
}

// Setup makes the workspace and returns the admin's token and id.
func (s recoveryServer) Setup() (string, string) {
	s.t.Helper()
	admin := setup(s.t, s.srv)
	unlimited(s.t, s.srv, admin)
	return admin, myID(s.t, s.srv, admin)
}

func (s recoveryServer) Join(admin, email string) (string, string) {
	s.t.Helper()
	return join(s.t, s.srv, admin, email)
}

// Reset sets a new password for id with an admin's link; the user gets a new key pair.
func (s recoveryServer) Reset(admin, id string) string {
	s.t.Helper()
	code, out := call(s.t, s.srv, "POST", "/api/reset/"+resetLink(s.t, s.srv, admin, id), "", map[string]any{
		"auth_key": authKey("bob new"), "salt": testSalt, "key": testKey, "device": app})
	if code != 200 {
		s.t.Fatalf("reset: %d %v", code, out)
	}
	return out["token"].(string)
}

func (s recoveryServer) Kid(token, id string) string {
	s.t.Helper()
	return kidOf(s.t, s.srv, token, id)
}

// randB64 is base64 of n random bytes, the shape of keys and ciphertexts.
func randB64(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

// sealedFor is a message sealed by from for every member: the shape readEnvelope takes.
func sealedFor(from string, kids map[string]string) map[string]any {
	keys := []any{}
	for user, kid := range kids {
		keys = append(keys, map[string]any{"user_id": user, "kid": kid, "enc": randB64(80)})
	}
	return map[string]any{"v": 1, "kid": kids[from], "nonce": randB64(24), "ct": randB64(40),
		"sig": randB64(64), "keys": keys}
}

func TestRecovery(t *testing.T) {
	s := newRecoveryServer(t)
	admin, _ := s.Setup()
	ada, adaID := s.Join(admin, "ada@x.co")
	bob, bobID := s.Join(admin, "bob@x.co")
	carol, carolID := s.Join(admin, "carol@x.co")
	_, out := s.Call("POST", "/api/dms", ada, map[string]any{"user_ids": []string{bobID}})
	dm := out["id"].(string)
	_, out = s.Call("POST", "/api/dms", ada, map[string]any{"user_ids": []string{carolID}})
	plainDM := out["id"].(string)
	_, out = s.Call("POST", "/api/dms", ada, map[string]any{"user_ids": []string{bobID, carolID}})
	group := out["id"].(string)
	kids := map[string]string{adaID: s.Kid(ada, adaID), bobID: s.Kid(ada, bobID)}
	all := map[string]string{adaID: kids[adaID], bobID: kids[bobID], carolID: s.Kid(ada, carolID)}
	if code, out := s.Call("POST", "/api/channels/"+group+"/messages", ada, map[string]any{
		"client_id": "00000000-0000-4000-9000-000000000000", "e2e": sealedFor(adaID, all)}); code != 201 {
		t.Fatalf("send to group: %d %v", code, out)
	}
	for i := range 3 {
		code, out := s.Call("POST", "/api/channels/"+dm+"/messages", ada, map[string]any{
			"client_id": fmt.Sprintf("00000000-0000-4000-8000-%012d", i), "e2e": sealedFor(adaID, kids)})
		if code != 201 {
			t.Fatalf("send: %d %v", code, out)
		}
	}

	// ada forgets her password; the reset gives her a new key
	ada = s.Reset(admin, adaID)
	newKid := s.Kid(bob, adaID)
	if newKid == kids[adaID] {
		t.Fatal("no new key")
	}
	path := "/api/dms/" + dm + "/key-requests"
	if code, _ := s.Call("POST", path, ada, map[string]any{"kid": kids[adaID]}); code != 400 {
		t.Fatalf("old kid: %d", code)
	}
	if code, _ := s.Call("POST", "/api/dms/"+plainDM+"/key-requests", ada, map[string]any{"kid": newKid}); code != 404 {
		t.Fatalf("plain dm: %d", code)
	}
	if code, out := s.Call("POST", path, ada, map[string]any{"kid": newKid}); code != 204 {
		t.Fatalf("ask: %d %v", code, out)
	}
	if _, out := s.Call("GET", "/api/key-requests", bob, nil); len(out["requests"].([]any)) != 1 {
		t.Fatalf("bob's requests: %v", out)
	}

	missing := "/api/dms/" + dm + "/missing-keys?user_id=" + adaID + "&kid=" + newKid
	if code, _ := s.Call("GET", missing, carol, nil); code != 404 {
		t.Fatalf("not a member: %d", code)
	}
	_, page := s.Call("GET", missing+"&limit=2", bob, nil)
	keys := page["messages"].([]any)
	if len(keys) != 2 || page["has_more"] != true || !strings.Contains(fmt.Sprint(keys[0].(map[string]any)["e2e"]), "kid:"+kids[bobID]) {
		t.Fatalf("first page: %v", page)
	}
	last := keys[1].(map[string]any)["id"].(string)
	if _, page = s.Call("GET", missing+"&after="+last, bob, nil); len(page["messages"].([]any)) != 1 || page["has_more"] != false {
		t.Fatalf("second page: %v", page)
	}

	give := "/api/dms/" + dm + "/message-keys"
	sealed := []any{}
	for _, k := range keys {
		sealed = append(sealed, map[string]any{"message_id": k.(map[string]any)["id"], "enc": randB64(80)})
	}
	for _, me := range []string{adaID, "0" + adaID, "+" + adaID} {
		if code, _ := s.Call("POST", give, ada, map[string]any{"user_id": me, "kid": newKid, "keys": sealed}); code != 400 {
			t.Fatalf("own keys as %q: %d", me, code)
		}
	}
	if code, _ := s.Call("POST", give, bob, map[string]any{"user_id": adaID, "kid": kids[adaID], "keys": sealed}); code != 409 {
		t.Fatalf("wrong kid: %d", code)
	}
	if code, _ := s.Call("POST", give, bob, map[string]any{"user_id": adaID, "kid": newKid,
		"keys": []any{map[string]any{"message_id": "1", "enc": randB64(48)}}}); code != 400 {
		t.Fatalf("short enc: %d", code)
	}
	if code, out := s.Call("POST", give, bob, map[string]any{"user_id": adaID, "kid": newKid, "keys": sealed}); code != 200 || out["added"] != 2.0 {
		t.Fatalf("give: %d %v", code, out)
	}
	if _, page = s.Call("GET", missing, bob, nil); len(page["messages"].([]any)) != 1 {
		t.Fatalf("left: %v", page)
	}
	// ada's messages now carry a key for her new kid
	_, msgs := s.Call("GET", "/api/channels/"+dm+"/messages", ada, nil)
	if !strings.Contains(fmt.Sprint(msgs["messages"].([]any)[0]), "kid:"+newKid) {
		t.Fatalf("messages: %v", msgs)
	}

	if code, _ := s.Call("DELETE", path+"/"+adaID, bob, nil); code != 204 {
		t.Fatalf("close: %d", code)
	}
	if _, out := s.Call("GET", "/api/key-requests", bob, nil); len(out["requests"].([]any)) != 0 {
		t.Fatalf("after close: %v", out)
	}
	if code, _ := s.Call("GET", missing, bob, nil); code != 409 {
		t.Fatalf("missing after close: %d", code)
	}
	// the next login asks for the same kid without opening it again; again does
	if code, _ := s.Call("POST", path, ada, map[string]any{"kid": newKid}); code != 204 {
		t.Fatalf("ask after close: %d", code)
	}
	if _, out := s.Call("GET", "/api/key-requests", bob, nil); len(out["requests"].([]any)) != 0 {
		t.Fatalf("opened again by a login: %v", out)
	}
	s.Call("POST", path, ada, map[string]any{"kid": newKid, "again": true})
	if _, out := s.Call("GET", "/api/key-requests", ada, nil); len(out["requests"].([]any)) != 1 {
		t.Fatalf("asked again, ada sees her own: %v", out)
	}
	if code, _ := s.Call("DELETE", path+"/"+adaID, ada, nil); code != 204 {
		t.Fatalf("ada closes her own: %d", code)
	}

	// in a group, another member only hides the request from themselves
	gpath := "/api/dms/" + group + "/key-requests"
	s.Call("POST", gpath, ada, map[string]any{"kid": newKid})
	count := func(who, want string, n int) {
		t.Helper()
		if _, out := s.Call("GET", "/api/key-requests", who, nil); len(out["requests"].([]any)) != n {
			t.Fatalf("%s's requests: %v", want, out)
		}
	}
	if code, _ := s.Call("DELETE", gpath+"/"+adaID, carol, nil); code != 204 {
		t.Fatalf("carol turns it down: %d", code)
	}
	count(carol, "carol", 0)
	count(bob, "bob", 1)
	_, page = s.Call("GET", "/api/dms/"+group+"/missing-keys?user_id="+adaID+"&kid="+newKid, bob, nil)
	id := page["messages"].([]any)[0].(map[string]any)["id"]
	s.Call("POST", "/api/dms/"+group+"/message-keys", bob, map[string]any{"user_id": adaID, "kid": newKid,
		"keys": []any{map[string]any{"message_id": id, "enc": randB64(80)}}})
	// bob was the last one: it ends for ada too
	s.Call("DELETE", gpath+"/"+adaID, bob, nil)
	count(ada, "ada", 0)
	// asked again, it shows to everyone once more
	s.Call("POST", gpath, ada, map[string]any{"kid": newKid, "again": true})
	count(carol, "carol", 1)
	if code, _ := s.Call("DELETE", gpath+"/"+adaID, ada, nil); code != 204 {
		t.Fatalf("ada ends her own: %d", code)
	}
	count(carol, "carol", 0)
}

// a message sent while a member was deactivated never comes back to them through a recovery.
func TestRecoverySkipsMessagesSentWhileDeactivated(t *testing.T) {
	for _, kind := range []string{"1:1", "group"} {
		t.Run(kind, func(t *testing.T) {
			s := newRecoveryServer(t)
			admin, _ := s.Setup()
			ada, adaID := s.Join(admin, "ada@x.co")
			bob, bobID := s.Join(admin, "bob@x.co")
			carol, carolID := s.Join(admin, "carol@x.co")
			_ = carol
			members := []string{bobID}
			if kind == "group" {
				members = append(members, carolID)
			}
			_, out := s.Call("POST", "/api/dms", ada, map[string]any{"user_ids": members})
			dm := out["id"].(string)
			n := 0
			send := func(token, from string, to map[string]string) string {
				t.Helper()
				n++
				code, out := s.Call("POST", "/api/channels/"+dm+"/messages", token, map[string]any{
					"client_id": fmt.Sprintf("00000000-0000-4000-8000-%012d", n), "e2e": sealedFor(from, to)})
				if code != 201 {
					t.Fatalf("send %d: %d %v", n, code, out)
				}
				return out["id"].(string)
			}
			withBob := map[string]string{adaID: s.Kid(ada, adaID), bobID: s.Kid(ada, bobID)}
			if kind == "group" {
				withBob[carolID] = s.Kid(ada, carolID)
			}
			before := send(ada, adaID, withBob)
			ownByBob := send(bob, bobID, withBob)

			// a message of another dm that bob holds an original copy of is out of this dm's reach
			_, daveID := s.Join(admin, "dave@x.co")
			_, out = s.Call("POST", "/api/dms", ada, map[string]any{"user_ids": []string{bobID, daveID}})
			other := out["id"].(string)
			code, out := s.Call("POST", "/api/channels/"+other+"/messages", ada, map[string]any{
				"client_id": "00000000-0000-4000-8000-0000000000ff",
				"e2e":       sealedFor(adaID, map[string]string{adaID: withBob[adaID], bobID: withBob[bobID], daveID: s.Kid(ada, daveID)})})
			if code != 201 {
				t.Fatalf("foreign send: %d %v", code, out)
			}
			foreign := out["id"].(string)

			if code, _ := s.Call("POST", "/api/users/"+bobID+"/deactivate", admin, nil); code != 204 {
				t.Fatalf("deactivate: %d", code)
			}
			withoutBob := map[string]string{adaID: withBob[adaID]}
			if kind == "group" {
				withoutBob[carolID] = withBob[carolID]
			}
			during := send(ada, adaID, withoutBob)
			during2 := send(ada, adaID, withoutBob)

			// back through an invite for the same email
			_, inv := s.Call("POST", "/api/invites", admin, map[string]any{"email": "bob@x.co", "role": "member"})
			body := map[string]any{"auth_key": randB64(32), "salt": randB64(16), "email": "bob@x.co", "display_name": "bob", "nick": "bob",
				"key":    map[string]string{"box": randB64(32), "sign": randB64(32), "locked": randB64(136)},
				"device": map[string]string{"platform": "macos", "name": "test"}}
			code, out = s.Call("POST", "/api/invites/"+inv["token"].(string)+"/accept", "", body)
			if code != 201 || out["user"].(map[string]any)["id"] != bobID {
				t.Fatalf("come back: %d %v", code, out)
			}
			bob = out["token"].(string)
			newKid := s.Kid(ada, bobID)
			if newKid == withBob[bobID] {
				t.Fatal("no new key after coming back")
			}
			path := "/api/dms/" + dm + "/key-requests"
			if code, out := s.Call("POST", path, bob, map[string]any{"kid": newKid}); code != 204 {
				t.Fatalf("ask: %d %v", code, out)
			}

			ids := func(token, kid string) map[string]bool {
				t.Helper()
				code, page := s.Call("GET", "/api/dms/"+dm+"/missing-keys?user_id="+bobID+"&kid="+kid, token, nil)
				if code != 200 {
					t.Fatalf("missing-keys: %d %v", code, page)
				}
				got := map[string]bool{}
				for _, m := range page["messages"].([]any) {
					got[m.(map[string]any)["id"].(string)] = true
				}
				return got
			}
			got := ids(ada, newKid)
			if !got[before] || !got[ownByBob] || got[during] || got[during2] || len(got) != 2 {
				t.Fatalf("listed %v, want only %s and %s (not %s %s)", got, before, ownByBob, during, during2)
			}

			// ada's client may send back more than it was shown
			var sealed []any
			for _, id := range []string{before, ownByBob, during, during2, "999999", foreign} {
				sealed = append(sealed, map[string]any{"message_id": id, "enc": randB64(80)})
			}
			code, out = s.Call("POST", "/api/dms/"+dm+"/message-keys", ada, map[string]any{"user_id": bobID, "kid": newKid, "keys": sealed})
			if code != 200 || out["added"] != 2.0 {
				t.Fatalf("give: %d %v", code, out)
			}
			if left := ids(ada, newKid); len(left) != 0 {
				t.Fatalf("still missing: %v", left)
			}
			// bob sees keys for his new kid on the two he had, none on the other two
			_, msgs := s.Call("GET", "/api/channels/"+dm+"/messages", bob, nil)
			has := map[string]bool{}
			for _, m := range msgs["messages"].([]any) {
				m := m.(map[string]any)
				has[m["id"].(string)] = strings.Contains(fmt.Sprint(m["e2e"]), "kid:"+newKid)
			}
			if !has[before] || !has[ownByBob] || has[during] || has[during2] {
				t.Fatalf("keys at the new kid: %v", has)
			}

			// a second reset: the original copies are still there, the other two still are not
			bob = s.Reset(admin, bobID)
			kid2 := s.Kid(ada, bobID)
			if code, _ := s.Call("POST", path, bob, map[string]any{"kid": kid2}); code != 204 {
				t.Fatalf("ask again: %d", code)
			}
			got = ids(ada, kid2)
			if !got[before] || !got[ownByBob] || len(got) != 2 {
				t.Fatalf("second recovery listed %v", got)
			}
		})
	}
}

// The edges of key recovery: bad input, strangers, a request that closes while
// keys are on their way, and a session that ends mid write.
func TestRecoveryEdges(t *testing.T) {
	t.Parallel()
	raw := testdb.New(t)
	hs := &hookStore{Store: raw}
	ks := &keysDown{hookStore: hs}
	st, err := settings.Load(context.Background(), auth.Guard(ks))
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(raw, func(int64) int { return 30 })
	hub := realtime.NewHub(a.Seen, func(int64) time.Duration { return time.Minute })
	srv := httptest.NewServer(New(Deps{Store: ks, Settings: st, Auth: a, Hub: hub, Disk: file.Disk{Dir: t.TempDir()}, Push: push.Log{},
		License: license.New(auth.Guard(ks), nil, hub), SetupCode: setupCode}))
	t.Cleanup(srv.Close)

	admin := setup(t, srv)
	unlimited(t, srv, admin)
	adminID := myID(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	carol, carolID := join(t, srv, admin, "carol@example.com")
	_, out := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	dm := out["id"].(string)
	_, out = call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID, carolID}})
	group := out["id"].(string)
	kids := map[string]string{adminID: kidOf(t, srv, admin, adminID), bobID: kidOf(t, srv, admin, bobID)}
	all := map[string]string{adminID: kids[adminID], bobID: kids[bobID], carolID: kidOf(t, srv, admin, carolID)}
	for ch, to := range map[string]map[string]string{dm: kids, group: all} {
		if code, out := call(t, srv, "POST", "/api/channels/"+ch+"/messages", admin, map[string]any{"client_id": clientID(), "e2e": env(kids[adminID], to)}); code != 201 {
			t.Fatalf("send: %d %v", code, out)
		}
	}

	// bob resets and asks in both
	bob = (recoveryServer{t, srv}).Reset(admin, bobID)
	newKid := kidOf(t, srv, admin, bobID)
	for _, ch := range []string{dm, group} {
		if code, out := call(t, srv, "POST", "/api/dms/"+ch+"/key-requests", bob, map[string]any{"kid": newKid}); code != 204 {
			t.Fatalf("ask: %d %v", code, out)
		}
	}

	path := "/api/dms/" + dm
	give := func(token string, body any) (int, map[string]any) {
		return call(t, srv, "POST", path+"/message-keys", token, body)
	}
	for name, tt := range map[string]struct {
		code        int
		method, url string
		token       string
		body        any
	}{
		"bad dm id":         {404, "POST", "/api/dms/x/key-requests", bob, map[string]any{"kid": newKid}},
		"ask, bad json":     {400, "POST", path + "/key-requests", bob, "x"},
		"missing, bad user": {400, "GET", path + "/missing-keys?user_id=x&kid=" + newKid, admin, nil},
		"give, stranger":    {404, "POST", path + "/message-keys", carol, map[string]any{"user_id": bobID, "kid": newKid}},
		"give, bad json":    {400, "POST", path + "/message-keys", admin, "x"},
		"close, stranger":   {404, "DELETE", path + "/key-requests/" + bobID, carol, nil},
		"close, bad user":   {404, "DELETE", path + "/key-requests/x", admin, nil},
		// no request of the admin there: nothing to hide
		"close, none": {204, "DELETE", path + "/key-requests/" + adminID, bob, nil},
	} {
		if code, out := call(t, srv, tt.method, tt.url, tt.token, tt.body); code != tt.code {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	many := make([]any, 501)
	for i := range many {
		many[i] = map[string]any{"message_id": "1", "enc": randB64(80)}
	}
	if code, out := give(admin, map[string]any{"user_id": bobID, "kid": newKid, "keys": many}); code != 400 || !strings.Contains(out["message"].(string), "500") {
		t.Fatalf("501 keys: %d %v", code, out)
	}

	// in the group carol gives the admin's message back and hides the request;
	// the admin has not, so it stays open and bob hears his keys came
	bobSocket := dial(t, srv, bob)
	_, page := call(t, srv, "GET", "/api/dms/"+group+"/missing-keys?user_id="+bobID+"&kid="+newKid, carol, nil)
	id := page["messages"].([]any)[0].(map[string]any)["id"]
	if code, out := call(t, srv, "POST", "/api/dms/"+group+"/message-keys", carol, map[string]any{"user_id": bobID, "kid": newKid,
		"keys": []any{map[string]any{"message_id": id, "enc": randB64(80)}}}); code != 200 || out["added"] != 1.0 {
		t.Fatalf("give in group: %d %v", code, out)
	}
	if code, _ := call(t, srv, "DELETE", "/api/dms/"+group+"/key-requests/"+bobID, carol, nil); code != 204 {
		t.Fatalf("hide: %d", code)
	}
	for i := 0; ; i++ {
		e := next(t, bobSocket)
		if e["type"] == "key_request.given" {
			if e["channel_id"] != group || e["user_id"] != bobID || e["by"] != carolID {
				t.Fatalf("given: %v", e)
			}
			break
		}
		if i > 10 {
			t.Fatal("no key_request.given")
		}
	}

	// bob closes his request while the admin's keys are on their way
	ctx := context.Background()
	dmID, _ := strconv.ParseInt(dm, 10, 64)
	bobN, _ := strconv.ParseInt(bobID, 10, 64)
	hs.before = func(context.Context) {
		hs.before = nil
		raw.Keys().CloseKeyRequest(ctx, dmID, bobN)
	}
	_, page = call(t, srv, "GET", path+"/missing-keys?user_id="+bobID+"&kid="+newKid, admin, nil)
	keys := []any{map[string]any{"message_id": page["messages"].([]any)[0].(map[string]any)["id"], "enc": randB64(80)}}
	if code, out := give(admin, map[string]any{"user_id": bobID, "kid": newKid, "keys": keys}); code != 409 || out["error"] != "no_key_request" {
		t.Fatalf("closed meanwhile: %d %v", code, out)
	}

	// a session that ends between the check at the door and the write writes nothing
	call(t, srv, "POST", path+"/key-requests", bob, map[string]any{"kid": newKid, "again": true})
	for name, try := range map[string]func(token string) int{
		"ask": func(token string) int {
			code, _ := call(t, srv, "POST", path+"/key-requests", token, map[string]any{"kid": kids[adminID]})
			return code
		},
		"give": func(token string) int {
			code, _ := give(token, map[string]any{"user_id": bobID, "kid": newKid, "keys": keys})
			return code
		},
		"close": func(token string) int {
			code, _ := call(t, srv, "DELETE", path+"/key-requests/"+bobID, token, nil)
			return code
		},
	} {
		token := loginUser(t, srv, "ada@example.com", "correct horse", "macos")
		hs.before = func(context.Context) {
			hs.before = nil
			raw.DB().Exec("DELETE FROM sessions WHERE token_hash = ?", auth.Hash(token))
		}
		if code := try(token); code != 401 {
			t.Errorf("%s: %d", name, code)
		}
	}
	hs.before = nil
	if _, out := call(t, srv, "GET", "/api/key-requests", admin, nil); len(out["requests"].([]any)) != 2 {
		t.Fatalf("bob's requests, for the admin: %v", out)
	}
	if _, page := call(t, srv, "GET", path+"/missing-keys?user_id="+bobID+"&kid="+newKid, admin, nil); len(page["messages"].([]any)) != 1 {
		t.Fatalf("nothing given by an ended session: %v", page)
	}

	// a key store that fails is a 500, never an answer made up
	ks.down.Store(true)
	for name, tt := range map[string]struct {
		method, url string
		body        any
	}{
		"ask":     {"POST", path + "/key-requests", map[string]any{"kid": kids[adminID]}},
		"list":    {"GET", "/api/key-requests", nil},
		"missing": {"GET", path + "/missing-keys?user_id=" + bobID + "&kid=" + newKid, nil},
	} {
		if code, out := call(t, srv, tt.method, tt.url, admin, tt.body); code != 500 || out["error"] != "internal" {
			t.Errorf("%s with the keys down: %d %v", name, code, out)
		}
	}
	ks.down.Store(false)
}

// keysDown is a store whose key reads fail while down.
type keysDown struct {
	*hookStore
	down atomic.Bool
}

func (s *keysDown) Keys() store.KeyStore {
	if s.down.Load() {
		return failingKeys{s.hookStore.Keys()}
	}
	return s.hookStore.Keys()
}

type failingKeys struct{ store.KeyStore }

var errKeysDown = errors.New("keys down")

func (failingKeys) Current(context.Context, []int64) (map[int64]int64, error) {
	return nil, errKeysDown
}
func (failingKeys) KeyRequest(context.Context, int64, int64) (int64, error) { return 0, errKeysDown }
func (failingKeys) KeyRequests(context.Context, int64) ([]model.KeyRequest, error) {
	return nil, errKeysDown
}

// Key recovery needs a session, and its writes share the user's write limit.
func TestRecoveryAuthAndLimit(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	for _, r := range [][2]string{{"POST", "/api/dms/1/key-requests"}, {"GET", "/api/key-requests"},
		{"GET", "/api/dms/1/missing-keys"}, {"POST", "/api/dms/1/message-keys"}, {"DELETE", "/api/dms/1/key-requests/1"}} {
		if code, out := call(t, srv, r[0], r[1], "", nil); code != 401 {
			t.Errorf("%s %s without a session: %d %v", r[0], r[1], code, out)
		}
	}
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"write.burst": 1, "write.per_min": 1})
	if code, _ := call(t, srv, "POST", "/api/dms/1/key-requests", admin, map[string]any{}); code == 429 {
		t.Fatal("first write limited")
	}
	if code, out := call(t, srv, "POST", "/api/dms/1/key-requests", admin, map[string]any{}); code != 429 || out["error"] != "too_many_writes" {
		t.Fatalf("over the limit: %d %v", code, out)
	}
	if code, _ := call(t, srv, "GET", "/api/key-requests", admin, nil); code != 200 {
		t.Fatalf("read over the limit: %d", code)
	}
}
