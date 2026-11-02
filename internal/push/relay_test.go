package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/model"
)

func TestRelay(t *testing.T) {
	var got []Message
	sender := senderFunc(func(_ context.Context, m Message) error {
		got = append(got, m)
		switch m.Token {
		case "gone":
			return ErrBadToken
		case "broken":
			return errors.New("apns: 400 BadTopic")
		case "busy":
			return fmt.Errorf("apns: 503: %w", ErrUnavailable)
		}
		return nil
	})
	now := time.Date(2026, 10, 14, 23, 0, 0, 0, time.UTC)
	secretA := strings.Repeat("1", 64)
	uidA := model.RelayUID(secretA)
	rs := &RelayServer{Sender: sender, Daily: 2, Quotas: map[string]int{uidA: 4}, Now: func() time.Time { return now }}
	srv := httptest.NewServer(rs)
	defer srv.Close()
	ctx := context.Background()
	relay := &Relay{URL: srv.URL + "/", Client: srv.Client(), Now: func() time.Time { return now }}
	from := func(uid, secret, platform, token string) Message {
		return Message{Platform: platform, Token: token, Data: map[string]string{"workspace": uid}, RelaySecret: secret}
	}

	m := Message{Platform: "ios", Token: "abc", Badge: 2, Collapse: "c:4",
		Data: map[string]string{"workspace": uidA, "channel_id": "4"}, RelaySecret: secretA}
	if err := relay.Send(ctx, m); err != nil {
		t.Fatal(err)
	}
	// the secret goes in the header, never in the payload
	if b1, _ := json.Marshal(got[0]); string(b1) != mustJSON(m) || strings.Contains(string(b1), secretA) {
		t.Fatalf("relayed %s", b1)
	}
	if err := relay.Send(ctx, from(uidA, secretA, "android", "gone")); !errors.Is(err, ErrBadToken) {
		t.Fatalf("gone: %v", err)
	}
	// only a category comes back, never the platform's details; a moment's trouble stays one
	if err := relay.Send(ctx, from(uidA, secretA, "android", "broken")); err == nil || errors.Is(err, ErrBadToken) ||
		strings.Contains(err.Error(), "BadTopic") || !strings.Contains(err.Error(), "push rejected") {
		t.Fatalf("broken: %v", err)
	}
	if err := relay.Send(ctx, from(uidA, secretA, "android", "busy")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("busy: %v", err)
	}

	// another server cannot push in this workspace's name, and it is not counted
	asked := len(got)
	other := &Relay{URL: srv.URL, Client: srv.Client()}
	if err := other.Send(ctx, from(uidA, strings.Repeat("2", 64), "ios", "abc")); err == nil || !strings.Contains(err.Error(), "does not belong") {
		t.Fatalf("someone else's uid: %v", err)
	}
	if err := other.Send(ctx, from(uidA, "short", "ios", "abc")); err == nil {
		t.Fatal("short secret was accepted")
	}
	if len(got) != asked {
		t.Fatal("a refused push was sent")
	}

	// four pushes a day for this uid; after that the relay is not asked again that day
	if err := relay.Send(ctx, m); !errors.Is(err, ErrQuota) {
		t.Fatalf("over quota: %v", err)
	}
	err := relay.Send(ctx, m)
	rs.mu.Lock()
	used := rs.used[uidA]
	rs.mu.Unlock()
	if !errors.Is(err, ErrQuota) || len(got) != asked || used != 4 {
		t.Fatalf("again over quota: %v, relay asked %d more", err, len(got)-asked)
	}

	// a uid without its own quota gets Daily; a's used up quota does not stop b's
	// pushes from the same server
	secretB := strings.Repeat("3", 64)
	for i := range 3 {
		if err := relay.Send(ctx, from(model.RelayUID(secretB), secretB, "ios", "abc")); (i < 2) != (err == nil) {
			t.Fatalf("uid b push %d: %v", i, err)
		}
	}
	// one ip pushes for at most newPerIP uids a day: a and b, then three more
	for i := range 4 {
		secret := fmt.Sprintf("%064x", i+1)
		err := relay.Send(ctx, from(model.RelayUID(secret), secret, "ios", "abc"))
		if (i < 3) != (err == nil) {
			t.Fatalf("new uid %d: %v", i, err)
		}
		// a moment's trouble, not a quota: it does not stop the server's pushes for the day
		if i == 3 && (!errors.Is(err, ErrUnavailable) || errors.Is(err, ErrQuota)) {
			t.Fatalf("network limit: %v", err)
		}
	}

	now = now.Add(2 * time.Hour) // the next day in UTC
	if err := relay.Send(ctx, m); err != nil {
		t.Fatalf("next day: %v", err)
	}

	for _, req := range []*http.Request{
		httptest.NewRequest("GET", "/v1/push", nil),
		httptest.NewRequest("POST", "/other", nil),
	} {
		rec := httptest.NewRecorder()
		rs.ServeHTTP(rec, req)
		if rec.Code != 404 {
			t.Fatalf("%s %s: %d", req.Method, req.URL.Path, rec.Code)
		}
	}
	req := httptest.NewRequest("POST", "/v1/push", nil)
	req.Header.Set("Authorization", "Bearer "+secretA)
	rec := httptest.NewRecorder()
	rs.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("empty body: %d", rec.Code)
	}
	// the token goes into a url path, data into the payload: both are narrow
	ws := map[string]string{"workspace": uidA}
	for _, bad := range []Message{
		{Platform: "ios", Token: "abc/../x?y", Data: ws},
		{Platform: "android", Token: "a b", Data: ws},
		{Platform: "web", Token: "abc", Data: ws},
		{Platform: "ios", Token: "", Data: ws},
		{Platform: "ios", Token: "abc", Data: map[string]string{"workspace": uidA, "aps": "x"}},
		{Platform: "ios", Token: "abc"},
		{Platform: "ios", Token: "abc", Data: map[string]string{"workspace": strings.Repeat("A", 32)}},
		{Platform: "ios", Token: "abc", Data: map[string]string{"workspace": "abc"}},
		{Platform: "ios", Token: "abc", Data: map[string]string{"workspace": uidA, "kind": "alert"}},
		{Platform: "ios", Token: "abc", Data: map[string]string{"workspace": uidA, "kind": "digest", "count": "5 new"}},
	} {
		b, _ := json.Marshal(bad)
		req := httptest.NewRequest("POST", "/v1/push", strings.NewReader(string(b)))
		req.Header.Set("Authorization", "Bearer "+secretA)
		rec := httptest.NewRecorder()
		rs.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Fatalf("%+v: %d", bad, rec.Code)
		}
	}
	if !relayable(Message{Platform: "ios", Token: "abc", Data: map[string]string{"workspace": uidA, "kind": "digest", "count": "12"}}) {
		t.Fatal("a digest is not relayable")
	}
	// a server that still sends the text is refused: pushes carry only ids
	req = httptest.NewRequest("POST", "/v1/push", strings.NewReader(`{"platform":"ios","token":"abc","title":"#general","body":"Ada: hi","data":{"workspace":"`+uidA+`"}}`))
	req.Header.Set("Authorization", "Bearer "+secretA)
	rec = httptest.NewRecorder()
	rs.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("push with text: %d", rec.Code)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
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
