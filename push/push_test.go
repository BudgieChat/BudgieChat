package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func p8(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func TestParseP8(t *testing.T) {
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if got, err := ParseP8(p8(t, ec)); err != nil || !got.Equal(ec) {
		t.Fatalf("ecdsa key: %v", err)
	}
	rs, _ := rsa.GenerateKey(rand.Reader, 1024)
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	for name, b := range map[string][]byte{"rsa": p8(t, rs), "p-384": p8(t, p384), "not pem": []byte("hello"), "bad der": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")})} {
		if _, err := ParseP8(b); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

// verify checks an ES256 JWT with the public key and returns its claims.
func verify(t *testing.T, jwt string, pub *ecdsa.PublicKey) map[string]any {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt: %s", jwt)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("jwt signature does not verify")
	}
	var head, claims map[string]any
	b, _ := base64.RawURLEncoding.DecodeString(parts[0])
	json.Unmarshal(b, &head)
	b, _ = base64.RawURLEncoding.DecodeString(parts[1])
	json.Unmarshal(b, &claims)
	if head["alg"] != "ES256" || head["kid"] != "KEY1" {
		t.Fatalf("jwt head: %v", head)
	}
	return claims
}

func TestAPNs(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	type got struct {
		r    *http.Request
		body map[string]any
	}
	reqs := make(chan got, 8)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		reqs <- got{r, body}
		switch {
		case strings.HasSuffix(r.URL.Path, "/gone"):
			w.WriteHeader(http.StatusGone)
			io.WriteString(w, `{"reason":"Unregistered"}`)
		case strings.HasSuffix(r.URL.Path, "/bad"):
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"reason":"BadDeviceToken"}`)
		case strings.HasSuffix(r.URL.Path, "/busy"):
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"reason":"TooManyRequests"}`)
		case strings.HasSuffix(r.URL.Path, "/other-app"):
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"reason":"DeviceTokenNotForTopic"}`)
		case strings.HasSuffix(r.URL.Path, "/expired"):
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"reason":"ExpiredProviderToken"}`)
		}
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	a := &APNs{Host: srv.URL, Topic: "com.budgiechat.budgie", KeyID: "KEY1", TeamID: "TEAM1", Key: key, Client: srv.Client()}
	ctx := context.Background()

	err := a.Send(ctx, Message{Platform: "ios", Token: "abc", Badge: 3, Collapse: "c:4",
		Data: map[string]string{"channel_id": "4"}})
	if err != nil {
		t.Fatal(err)
	}
	g := <-reqs
	if g.r.ProtoMajor != 2 || g.r.URL.Path != "/3/device/abc" || g.r.Header.Get("apns-topic") != "com.budgiechat.budgie" ||
		g.r.Header.Get("apns-collapse-id") != "c:4" || g.r.Header.Get("apns-push-type") != "alert" {
		t.Fatalf("request: %v %s %v", g.r.Proto, g.r.URL.Path, g.r.Header)
	}
	claims := verify(t, strings.TrimPrefix(g.r.Header.Get("authorization"), "bearer "), &key.PublicKey)
	if claims["iss"] != "TEAM1" {
		t.Fatalf("claims: %v", claims)
	}
	aps := g.body["aps"].(map[string]any)
	if aps["badge"] != 3.0 || aps["thread-id"] != "c:4" || aps["alert"].(map[string]any)["body"] != "New message" ||
		aps["mutable-content"] != 1.0 || g.body["channel_id"] != "4" {
		t.Fatalf("payload: %v", g.body)
	}

	// the same jwt is used until it is 50 minutes old
	first := a.jwt
	if j, _ := a.token(time.Now().Add(49 * time.Minute)); j != first {
		t.Fatal("jwt made again too soon")
	}
	if j, _ := a.token(time.Now().Add(51 * time.Minute)); j == first {
		t.Fatal("old jwt kept")
	}

	if err := a.Send(ctx, Message{Token: "abc", Collapse: "c:4", Clear: true}); err != nil {
		t.Fatal(err)
	}
	if g := <-reqs; g.body["clear"] != true || g.body["aps"].(map[string]any)["sound"] != nil {
		t.Fatalf("clear payload: %v", g.body)
	}
	for token, want := range map[string]error{"gone": ErrBadToken, "bad": ErrBadToken, "other-app": ErrWrongApp, "busy": ErrUnavailable} {
		if err := a.Send(ctx, Message{Token: token}); !errors.Is(err, want) || want == ErrWrongApp && !errors.Is(err, ErrBadToken) {
			t.Errorf("%s: %v", token, err)
		}
		<-reqs
	}
	// a refused jwt is not used again
	used := a.jwt
	if err := a.Send(ctx, Message{Token: "expired"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("expired: %v", err)
	}
	<-reqs
	if j, _ := a.token(time.Now()); j == used {
		t.Error("refused jwt kept")
	}
}

func TestFCM(t *testing.T) {
	type got struct {
		r    *http.Request
		body map[string]any
	}
	reqs := make(chan got, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		reqs <- got{r, body}
		switch body["message"].(map[string]any)["token"] {
		case "gone":
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`)
		case "broken":
			w.WriteHeader(http.StatusInternalServerError)
		case "wrong-project":
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":{"status":"NOT_FOUND","message":"Requested entity was not found."}}`)
		case "bad-request":
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"status":"INVALID_ARGUMENT"}}`)
		case "malformed":
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"code":400,"message":"The registration token is not a valid FCM registration token","status":"INVALID_ARGUMENT",`+
				`"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"INVALID_ARGUMENT"},`+
				`{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"message.token","description":"Invalid registration token"}]}]}}`)
		case "other-app":
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":{"status":"PERMISSION_DENIED","details":[{"errorCode":"SENDER_ID_MISMATCH"}]}}`)
		}
	}))
	defer srv.Close()
	f := &FCM{Host: srv.URL, ProjectID: "budgie", Tokens: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "secret"}), Client: srv.Client()}
	ctx := context.Background()

	if err := f.Send(ctx, Message{Platform: "android", Token: "abc", Badge: 2, Collapse: "c:4", Data: map[string]string{"channel_id": "4"}}); err != nil {
		t.Fatal(err)
	}
	g := <-reqs
	msg := g.body["message"].(map[string]any)
	data := msg["data"].(map[string]any)
	if g.r.URL.Path != "/v1/projects/budgie/messages:send" || g.r.Header.Get("Authorization") != "Bearer secret" ||
		data["tag"] != "c:4" || data["badge"] != "2" || data["channel_id"] != "4" || data["clear"] != nil || len(data) != 3 ||
		msg["android"].(map[string]any)["priority"] != "HIGH" || msg["notification"] != nil {
		t.Fatalf("request: %s %v", g.r.URL.Path, g.body)
	}
	f.Send(ctx, Message{Token: "abc", Collapse: "c:4", Clear: true})
	if msg := (<-reqs).body["message"].(map[string]any); msg["android"].(map[string]any)["priority"] != "NORMAL" || msg["data"].(map[string]any)["clear"] != "1" {
		t.Fatalf("clear: %v", msg)
	}
	if err := f.Send(ctx, Message{Token: "gone"}); !errors.Is(err, ErrBadToken) {
		t.Fatalf("gone: %v", err)
	}
	<-reqs
	// a malformed token is dropped like a dead one, not sent again on every push
	if err := f.Send(ctx, Message{Token: "malformed"}); !errors.Is(err, ErrBadToken) {
		t.Fatalf("malformed: %v", err)
	}
	<-reqs
	if err := f.Send(ctx, Message{Token: "other-app"}); !errors.Is(err, ErrWrongApp) || !errors.Is(err, ErrBadToken) {
		t.Fatalf("other-app: %v", err)
	}
	<-reqs
	if err := f.Send(ctx, Message{Token: "broken"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("broken: %v", err)
	}
	<-reqs
	// a 404 without UNREGISTERED is a wrong project, not a dead token
	for _, token := range []string{"wrong-project", "bad-request"} {
		if err := f.Send(ctx, Message{Token: token}); err == nil || errors.Is(err, ErrBadToken) || errors.Is(err, ErrUnavailable) {
			t.Fatalf("%s: %v", token, err)
		}
		<-reqs
	}
}

func TestDirect(t *testing.T) {
	var sent []string
	rec := senderFunc(func(_ context.Context, m Message) error { sent = append(sent, m.Platform); return nil })
	d := Direct{IOS: rec}
	if err := d.Send(context.Background(), Message{Platform: "ios"}); err != nil || len(sent) != 1 {
		t.Fatalf("ios: %v", err)
	}
	if err := d.Send(context.Background(), Message{Platform: "android"}); err == nil {
		t.Fatal("android is not set up")
	}
	if err := (Log{}).Send(context.Background(), Message{Platform: "ios"}); err != nil {
		t.Fatal(err)
	}
}

type senderFunc func(context.Context, Message) error

func (f senderFunc) Send(ctx context.Context, m Message) error { return f(ctx, m) }

func TestFCMFromJSON(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	sa, _ := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "budgie-prod", "client_email": "push@budgie-prod.iam.gserviceaccount.com",
		"private_key": string(p8(t, key)), "token_uri": "https://oauth2.googleapis.com/token",
	})
	f, err := FCMFromJSON(context.Background(), sa)
	if err != nil || f.ProjectID != "budgie-prod" || f.Tokens == nil || f.Client.Timeout == 0 {
		t.Fatalf("%+v %v", f, err)
	}
	// any other credential type is refused
	user, _ := json.Marshal(map[string]string{"type": "authorized_user", "client_id": "x", "client_secret": "y", "refresh_token": "z"})
	if _, err := FCMFromJSON(context.Background(), user); err == nil {
		t.Fatal("authorized_user file was accepted")
	}
}

// A transport error must not carry the device token from the url into the log.
func TestAPNsErrorHasNoToken(t *testing.T) {
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	a := &APNs{Host: "http://127.0.0.1:1", Topic: "t", KeyID: "K", TeamID: "T", Key: ec, Client: http.DefaultClient}
	for _, tok := range []string{"abcdef0123456789", "bad%zz"} {
		err := a.Send(context.Background(), Message{Platform: "ios", Token: tok})
		if err == nil || strings.Contains(err.Error(), tok) {
			t.Fatalf("%s: %v", tok, err)
		}
	}
}

// a late ExpiredProviderToken for an old jwt must not throw away the new one:
// Apple refuses a jwt made again too soon
func TestLateExpiredAnswerKeepsTheNewJWT(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	got, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- struct{}{}
		<-release
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"reason":"ExpiredProviderToken"}`)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	a := &APNs{Host: srv.URL, Topic: "t", KeyID: "K", TeamID: "T", Key: key, Client: srv.Client()}
	done := make(chan error)
	go func() { done <- a.Send(context.Background(), Message{Token: "abc"}) }()
	<-got
	// meanwhile another answer refused the old jwt and a new one was made
	a.mu.Lock()
	a.jwt = ""
	a.mu.Unlock()
	fresh, _ := a.token(time.Now())
	close(release)
	if err := <-done; !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if j, _ := a.token(time.Now()); j != fresh {
		t.Fatal("the new jwt was thrown away")
	}
}
