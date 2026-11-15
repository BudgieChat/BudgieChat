package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRelay(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m Message
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Error(err)
		}
		switch m.Token {
		case "gone":
			w.WriteHeader(http.StatusGone)
		case "busy":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "badkey":
			w.WriteHeader(http.StatusUnauthorized)
		case "refused":
			w.WriteHeader(http.StatusForbidden)
		case "broken":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	relay, err := NewRelay(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	// a workspace per token: a failure pauses its workspace
	send := func(token string) error {
		return relay.Send(context.Background(), Message{Platform: "ios", Token: token, RelayKey: "bdg_K", RelaySecret: "s", Data: map[string]string{"workspace": token}})
	}
	if err := send("ok"); err != nil {
		t.Fatal(err)
	}
	if err := send("gone"); !errors.Is(err, ErrBadToken) {
		t.Fatalf("gone: %v", err)
	}
	if err := send("busy"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("busy: %v", err)
	}
	for _, token := range []string{"badkey", "refused", "broken"} {
		if err := send(token); err == nil || errors.Is(err, ErrBadToken) || errors.Is(err, ErrQuota) || errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPaused) {
			t.Fatalf("%s: %v", token, err)
		}
	}
}

func TestRelaySendsKeyAndSecretInHeadersOnly(t *testing.T) {
	var gotAuth, gotSecret, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotAuth, gotSecret, gotBody = r.Header.Get("Authorization"), r.Header.Get("X-Relay-Secret"), string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	relay, _ := NewRelay(srv.URL)
	m := Message{Platform: "ios", Token: "abc", RelayKey: "bdg_THEKEY", RelaySecret: "thesecret", Data: map[string]string{"workspace": "a"}}
	if err := relay.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer bdg_THEKEY" || gotSecret != "thesecret" {
		t.Fatalf("headers: %q %q", gotAuth, gotSecret)
	}
	if strings.Contains(gotBody, "bdg_THEKEY") || strings.Contains(gotBody, "thesecret") {
		t.Fatalf("body: %s", gotBody)
	}
}

func TestRelayWithoutAKeySendsNothing(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked++ }))
	defer srv.Close()
	relay, _ := NewRelay(srv.URL)
	err := relay.Send(context.Background(), Message{Platform: "ios", Token: "abc", RelaySecret: "s", Data: map[string]string{"workspace": "a"}})
	if !errors.Is(err, ErrNoKey) || asked != 0 {
		t.Fatalf("%v, asked %d", err, asked)
	}
}

// a redirect must not carry the secret to another host: Go drops only Authorization.
func TestRelayDoesNotFollowRedirects(t *testing.T) {
	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("X-Relay-Secret")
	}))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer srv.Close()
	relay, _ := NewRelay(srv.URL)
	err := relay.Send(context.Background(), Message{Platform: "ios", Token: "abc", RelayKey: "bdg_K", RelaySecret: "thesecret", Data: map[string]string{"workspace": "a"}})
	if err == nil || leaked != "" {
		t.Fatalf("err %v, leaked %q", err, leaked)
	}
	if _, err := relay.Usage(context.Background(), "bdg_K", "thesecret"); err == nil || leaked != "" {
		t.Fatalf("usage: err %v, leaked %q", err, leaked)
	}
}

// a bought plan must start working soon, not at the end of the month.
func TestUsedUpQuotaIsAskedAgainAfterAnHour(t *testing.T) {
	asked := 0
	over := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if over {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	relay, _ := NewRelay(srv.URL)
	relay.Now = func() time.Time { return now }
	send := func(uid string) error {
		return relay.Send(context.Background(), Message{Platform: "ios", Token: "abc", RelayKey: "bdg_K", RelaySecret: "s", Data: map[string]string{"workspace": uid}})
	}
	if err := send("a"); !errors.Is(err, ErrQuota) {
		t.Fatalf("over: %v", err)
	}
	if err := send("a"); !errors.Is(err, ErrQuota) || asked != 1 {
		t.Fatalf("still over: %v, asked %d", err, asked)
	}
	over = false
	// another workspace of the server is not held back
	if err := send("b"); err != nil || asked != 2 {
		t.Fatalf("other workspace: %v, asked %d", err, asked)
	}
	now = now.Add(59 * time.Minute)
	if err := send("a"); !errors.Is(err, ErrQuota) {
		t.Fatalf("59 minutes: %v", err)
	}
	now = now.Add(2 * time.Minute)
	if err := send("a"); err != nil {
		t.Fatalf("after an hour: %v", err)
	}
}

func TestNewRelayNeedsHTTPS(t *testing.T) {
	for _, good := range []string{"https://relay.example.com", "http://localhost:8090", "http://127.0.0.1:8090/", "http://[::1]:8090"} {
		if _, err := NewRelay(good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	// the key and the secret must not cross a network in clear
	for _, bad := range []string{"", "relay.example.com", "http://relay.example.com", "http://192.168.1.5:8090", "ftp://relay.example.com", "https://"} {
		if _, err := NewRelay(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestRelayUsage(t *testing.T) {
	code := http.StatusOK
	var gotAuth, gotSecret string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/usage" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		gotAuth, gotSecret = r.Header.Get("Authorization"), r.Header.Get("X-Relay-Secret")
		w.WriteHeader(code)
		if code == http.StatusOK {
			w.Write([]byte(`{"plan":"free","month":"2026-11","used":12,"limit":10000}`))
		}
	}))
	defer srv.Close()
	relay, _ := NewRelay(srv.URL)
	u, err := relay.Usage(context.Background(), "bdg_K", "thesecret")
	if err != nil || u != (Usage{Plan: "free", Month: "2026-11", Used: 12, Limit: 10000}) {
		t.Fatalf("%+v %v", u, err)
	}
	if gotAuth != "Bearer bdg_K" || gotSecret != "thesecret" {
		t.Fatalf("headers: %q %q", gotAuth, gotSecret)
	}
	for _, c := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		code = c
		_, err := relay.Usage(context.Background(), "bdg_K", "thesecret")
		if err == nil || strings.Contains(err.Error(), "thesecret") || strings.Contains(err.Error(), "bdg_K") {
			t.Errorf("%d: %v", c, err)
		}
	}
}

func TestDirectFromEnv(t *testing.T) {
	dir := t.TempDir()
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	os.WriteFile(filepath.Join(dir, "key.p8"), p8(t, ec), 0o600)
	rs, _ := rsa.GenerateKey(rand.Reader, 2048)
	sa, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": "p", "client_email": "a@p.iam.gserviceaccount.com",
		"private_key": string(p8(t, rs)), "token_uri": "https://oauth2.googleapis.com/token"})
	os.WriteFile(filepath.Join(dir, "fcm.json"), sa, 0o600)

	t.Setenv("APNS_KEY_FILE", "")
	t.Setenv("FCM_CREDENTIALS_FILE", "")
	if d, err := DirectFromEnv(context.Background()); err != nil || d.IOS != nil || d.Android != nil {
		t.Fatalf("nothing set: %+v %v", d, err)
	}
	t.Setenv("APNS_KEY_FILE", filepath.Join(dir, "key.p8"))
	t.Setenv("APNS_TOPIC", "com.budgiechat.budgie")
	t.Setenv("APNS_SANDBOX", "1")
	t.Setenv("FCM_CREDENTIALS_FILE", filepath.Join(dir, "fcm.json"))
	d, err := DirectFromEnv(context.Background())
	if err != nil || d.IOS.(*APNs).Host != "https://api.sandbox.push.apple.com" || d.IOS.(*APNs).Topic != "com.budgiechat.budgie" || d.Android.(*FCM).ProjectID != "p" {
		t.Fatalf("both set: %+v %v", d, err)
	}
	for _, env := range []string{"APNS_KEY_FILE", "FCM_CREDENTIALS_FILE"} {
		t.Setenv(env, filepath.Join(dir, "missing"))
		if _, err := DirectFromEnv(context.Background()); err == nil {
			t.Fatalf("%s missing: no error", env)
		}
		t.Setenv(env, "")
	}
	os.WriteFile(filepath.Join(dir, "bad"), []byte("x"), 0o600)
	for _, env := range []string{"APNS_KEY_FILE", "FCM_CREDENTIALS_FILE"} {
		t.Setenv(env, filepath.Join(dir, "bad"))
		if _, err := DirectFromEnv(context.Background()); err == nil {
			t.Fatalf("%s bad: no error", env)
		}
		t.Setenv(env, "")
	}
}

// a relay that is down or refuses the key is not asked for every token: the
// workspace waits a bit, other workspaces do not.
func TestFailingRelayPausesTheWorkspace(t *testing.T) {
	code := 0
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.WriteHeader(code)
	}))
	defer srv.Close()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	for _, c := range []int{0, http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusInternalServerError,
		http.StatusUnauthorized, http.StatusForbidden} {
		relay, _ := NewRelay(srv.URL)
		if c == 0 {
			relay.URL = down.URL // nothing listens
		}
		relay.Now = func() time.Time { return now }
		send := func(uid string) error {
			return relay.Send(context.Background(), Message{Platform: "ios", Token: "abc", RelayKey: "bdg_K", RelaySecret: "s", Data: map[string]string{"workspace": uid}})
		}
		code, asked = c, 0
		if err := send("a"); err == nil || errors.Is(err, ErrPaused) {
			t.Fatalf("%d first: %v", c, err)
		}
		before := asked
		if err := send("a"); !errors.Is(err, ErrPaused) || errors.Is(err, ErrUnavailable) || asked != before {
			t.Fatalf("%d paused: %v, asked %d", c, err, asked-before)
		}
		code = http.StatusNoContent
		if c != 0 {
			if err := send("b"); err != nil {
				t.Fatalf("%d other workspace: %v", c, err)
			}
			relay.URL = srv.URL
		}
		relay.Now = func() time.Time { return now.Add(31 * time.Second) }
		relay.URL = srv.URL
		if err := send("a"); err != nil {
			t.Fatalf("%d after the pause: %v", c, err)
		}
	}
	// a dead token or a bad push is about that push, not the relay
	for _, c := range []int{http.StatusGone, http.StatusBadRequest} {
		relay, _ := NewRelay(srv.URL)
		code, asked = c, 0
		relay.Send(context.Background(), Message{Platform: "ios", Token: "abc", RelayKey: "bdg_K", RelaySecret: "s", Data: map[string]string{"workspace": "a"}})
		relay.Send(context.Background(), Message{Platform: "ios", Token: "abc", RelayKey: "bdg_K", RelaySecret: "s", Data: map[string]string{"workspace": "a"}})
		if asked != 2 {
			t.Fatalf("%d paused: asked %d", c, asked)
		}
	}
}
