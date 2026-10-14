package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRelay(t *testing.T) {
	var got []Message
	sender := senderFunc(func(_ context.Context, m Message) error {
		got = append(got, m)
		switch m.Token {
		case "gone":
			return ErrBadToken
		case "broken":
			return errors.New("apns is down")
		}
		return nil
	})
	now := time.Date(2026, 10, 14, 23, 0, 0, 0, time.UTC)
	rs := &RelayServer{Sender: sender, Quotas: map[string]int{"server-a": 3}, Now: func() time.Time { return now }}
	srv := httptest.NewServer(rs)
	defer srv.Close()
	ctx := context.Background()
	relay := Relay{URL: srv.URL + "/", Key: "server-a", Client: srv.Client()}

	m := Message{Platform: "ios", Token: "abc", Title: "#general", Body: "Ada: hi", Badge: 2, Collapse: "c:4", Data: map[string]string{"channel_id": "4"}}
	if err := relay.Send(ctx, m); err != nil {
		t.Fatal(err)
	}
	if b1, _ := json.Marshal(got[0]); string(b1) != mustJSON(m) {
		t.Fatalf("relayed %s", b1)
	}
	if err := relay.Send(ctx, Message{Token: "gone"}); !errors.Is(err, ErrBadToken) {
		t.Fatalf("gone: %v", err)
	}
	if err := relay.Send(ctx, Message{Token: "broken"}); err == nil || errors.Is(err, ErrBadToken) {
		t.Fatalf("broken: %v", err)
	}
	// three pushes a day for this key
	if err := relay.Send(ctx, m); !errors.Is(err, ErrQuota) {
		t.Fatalf("over quota: %v", err)
	}
	now = now.Add(2 * time.Hour) // the next day in UTC
	if err := relay.Send(ctx, m); err != nil {
		t.Fatalf("next day: %v", err)
	}

	if err := (Relay{URL: srv.URL, Key: "nope", Client: srv.Client()}).Send(ctx, m); err == nil {
		t.Fatal("unknown key was accepted")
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
	req.Header.Set("Authorization", "Bearer server-a")
	rec := httptest.NewRecorder()
	rs.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("empty body: %d", rec.Code)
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
