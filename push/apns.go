package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// APNs sends with a token based (.p8) key over HTTP/2.
type APNs struct {
	Host   string // https://api.push.apple.com, or api.sandbox.push.apple.com for dev builds
	Topic  string // the bundle id
	KeyID  string
	TeamID string
	Key    *ecdsa.PrivateKey
	Client *http.Client // Go speaks HTTP/2 to APNs on its own

	mu    sync.Mutex
	jwt   string
	jwtAt time.Time
}

// ParseP8 reads the .p8 key file Apple gives.
func ParseP8(b []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("p8 key is not pem")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("p8 key is not an ecdsa key")
	}
	// token writes r and s as 32 byte halves; another curve would panic on the first push
	if ec.Curve != elliptic.P256() {
		return nil, errors.New("p8 key is not a P-256 key")
	}
	return ec, nil
}

// token is the provider JWT. Apple refuses one made again sooner than 20
// minutes and one older than an hour, so it is made again after 50 minutes.
func (a *APNs) token(now time.Time) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.jwt != "" && now.Sub(a.jwtAt) < 50*time.Minute {
		return a.jwt, nil
	}
	enc := base64.RawURLEncoding
	head, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": a.KeyID})
	claims, _ := json.Marshal(map[string]any{"iss": a.TeamID, "iat": now.Unix()})
	unsigned := enc.EncodeToString(head) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, a.Key, sum[:])
	if err != nil {
		return "", err
	}
	// JWT wants r and s as two 32 byte numbers, not ASN.1
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	a.jwt, a.jwtAt = unsigned+"."+enc.EncodeToString(sig), now
	return a.jwt, nil
}

func (a *APNs) Send(ctx context.Context, m Message) error {
	jwt, err := a.token(time.Now())
	if err != nil {
		return err
	}
	aps := map[string]any{"badge": m.Badge, "thread-id": m.Collapse}
	if m.Clear {
		// the Notification Service Extension removes the shown ones and shows nothing
		aps["alert"] = map[string]string{"title": "", "body": ""}
		aps["mutable-content"] = 1
	} else {
		// no text leaves the server: the extension fetches the message and writes
		// the notification, this shows only when it cannot
		aps["alert"] = map[string]string{"title": "", "body": "New message"}
		aps["sound"] = "default"
		aps["mutable-content"] = 1
	}
	payload := map[string]any{"aps": aps, "clear": m.Clear}
	for k, v := range m.Data {
		payload[k] = v
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, "POST", a.Host+"/3/device/"+m.Token, bytes.NewReader(body))
	if err != nil {
		return noURL(err)
	}
	req.Header.Set("authorization", "bearer "+jwt)
	req.Header.Set("apns-topic", a.Topic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", "10")
	if m.Collapse != "" {
		req.Header.Set("apns-collapse-id", m.Collapse)
	}
	resp, err := a.Client.Do(req)
	if err != nil {
		return noURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var reason struct{ Reason string }
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	json.Unmarshal(b, &reason)
	switch {
	case reason.Reason == "DeviceTokenNotForTopic":
		return ErrWrongApp
	case resp.StatusCode == http.StatusGone, reason.Reason == "BadDeviceToken", reason.Reason == "Unregistered":
		return ErrBadToken
	case reason.Reason == "ExpiredProviderToken", reason.Reason == "InvalidProviderToken":
		// the cached JWT is refused: make a new one, and the caller's second try uses it.
		// Only if it is still the one this request used, not one made since.
		a.mu.Lock()
		if a.jwt == jwt {
			a.jwt = ""
		}
		a.mu.Unlock()
		return fmt.Errorf("apns: %d %s: %w", resp.StatusCode, reason.Reason, ErrUnavailable)
	case unavailable(resp.StatusCode):
		return fmt.Errorf("apns: %d %s: %w", resp.StatusCode, reason.Reason, ErrUnavailable)
	}
	return fmt.Errorf("apns: %d %s", resp.StatusCode, reason.Reason)
}

// noURL drops the request url from err: an APNs url ends in the device token,
// and the error goes to the log.
func noURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}
