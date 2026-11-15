package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var (
	ErrQuota = errors.New("push relay quota is used up")
	// ErrNoKey: the workspace has no relay key yet, so its pushes are not sent
	ErrNoKey = errors.New("no push relay key")
	// ErrPaused: the relay failed a moment ago for this workspace, so it is not asked
	ErrPaused = errors.New("push relay paused after a failure")
)

// quotaWait is how long a used up quota keeps a workspace from asking the relay.
// The month's end is too long: a new plan works from the next try.
const quotaWait = time.Hour

// downWait is how long a relay that is down, or refuses the key, is not asked.
// Pushes go one at a time, so a dead relay would hold every one for its timeout.
const downWait = 30 * time.Second

// Usage is where a workspace's month stands on the relay.
type Usage struct {
	Plan  string `json:"plan"`
	Month string `json:"month"`
	Used  int    `json:"used"`
	Limit int    `json:"limit"`
}

// Relay sends through Budgie Cloud. Self-hosted servers need it because the store
// apps are signed with Budgie's APNs and FCM keys. Make it with NewRelay.
type Relay struct {
	URL    string
	Client *http.Client
	Now    func() time.Time // nil is time.Now

	mu        sync.Mutex
	paused    map[string]pause // workspace uid -> when to ask again
	warnedKey map[string]bool  // workspace uid -> its missing key is logged
}

// NewRelay takes https, or plain http to this machine: the key and the secret go in every request.
func NewRelay(raw string) (*Relay, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil, errors.New("PUSH_RELAY_URL must be like https://cloud.example.com")
	}
	host := u.Hostname()
	if u.Scheme != "https" && (u.Scheme != "http" || host != "localhost" && !net.ParseIP(host).IsLoopback()) {
		return nil, errors.New("PUSH_RELAY_URL must be https")
	}
	return &Relay{URL: raw, Client: &http.Client{Timeout: 10 * time.Second,
		// a redirect would carry the secret header to the next host
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (r *Relay) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

type pause struct {
	until time.Time
	err   error
}

// Send stops asking the relay for a workspace for a while once it says that
// workspace's quota is used up, or fails as a whole, and logs that once.
func (r *Relay) Send(ctx context.Context, m Message) error {
	uid := m.Data["workspace"]
	if m.RelayKey == "" {
		r.mu.Lock()
		defer r.mu.Unlock()
		if !r.warnedKey[uid] {
			if r.warnedKey == nil {
				r.warnedKey = map[string]bool{}
			}
			r.warnedKey[uid] = true
			slog.Warn("no relay key, pushes are not sent: add one in the admin settings", "workspace", uid)
		}
		return ErrNoKey
	}
	r.mu.Lock()
	p := r.paused[uid]
	r.mu.Unlock()
	if r.now().Before(p.until) {
		return p.err
	}
	down, err := r.send(ctx, m)
	wait := downWait
	switch {
	case errors.Is(err, ErrQuota):
		wait = quotaWait
		p.err = ErrQuota
		slog.Warn("push relay quota is used up, no pushes for an hour", "workspace", uid)
	case down:
		// not ErrUnavailable: the caller's retry would only wait for the same answer
		p.err = fmt.Errorf("%w: %v", ErrPaused, err)
		slog.Warn("push relay failed, no pushes for 30 seconds", "workspace", uid, "err", err)
	default:
		return err
	}
	r.mu.Lock()
	if r.paused == nil {
		r.paused = map[string]pause{}
	}
	r.paused[uid] = pause{r.now().Add(wait), p.err}
	r.mu.Unlock()
	return err
}

func (r *Relay) do(ctx context.Context, method, path, key, secret string, body io.Reader) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(r.URL, "/")+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Relay-Secret", secret)
	resp, err := r.Client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	// read to the end, so the connection is used again
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, b, nil
}

func refused(status int, b []byte) error {
	switch status {
	case http.StatusUnauthorized:
		return errors.New("push relay: the relay key is not valid")
	case http.StatusForbidden:
		return errors.New("push relay: the key belongs to another server or its workspace is disabled")
	}
	return fmt.Errorf("push relay: %d %s", status, bytes.TrimSpace(b))
}

// send says down when the relay itself fails: no answer, 5xx, or the key refused.
func (r *Relay) send(ctx context.Context, m Message) (down bool, err error) {
	body, _ := json.Marshal(m)
	status, b, err := r.do(ctx, "POST", "/v1/push", m.RelayKey, m.RelaySecret, bytes.NewReader(body))
	if err != nil {
		return true, err
	}
	switch status {
	case http.StatusNoContent:
		return false, nil
	case http.StatusGone:
		return false, ErrBadToken
	case http.StatusTooManyRequests:
		return false, ErrQuota
	case http.StatusServiceUnavailable:
		return true, fmt.Errorf("push relay: %s: %w", bytes.TrimSpace(b), ErrUnavailable)
	}
	return status >= 500 || status == http.StatusUnauthorized || status == http.StatusForbidden, refused(status, b)
}

// Usage asks the relay how the workspace's month stands.
func (r *Relay) Usage(ctx context.Context, key, secret string) (Usage, error) {
	var u Usage
	status, b, err := r.do(ctx, "GET", "/v1/usage", key, secret, nil)
	if err != nil {
		return u, err
	}
	if status != http.StatusOK {
		return u, refused(status, b)
	}
	return u, json.Unmarshal(b, &u)
}
