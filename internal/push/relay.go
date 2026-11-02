package push

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/model"
)

var ErrQuota = errors.New("push relay quota is used up for today")

// Relay sends through the Budgie push relay. Self-hosted servers need it because
// the store apps are signed with Budgie's APNs and FCM keys. Use it as a pointer:
// it remembers a used up quota.
type Relay struct {
	URL    string
	Client *http.Client
	Now    func() time.Time // nil is time.Now

	mu       sync.Mutex
	quotaDay map[string]string // workspace uid -> the UTC day the relay said its quota is used up
}

func (r *Relay) day() string {
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	return now().UTC().Format(time.DateOnly)
}

// Send stops asking the relay for a workspace for the rest of a UTC day once it
// says that workspace's quota is used up, and logs that once.
func (r *Relay) Send(ctx context.Context, m Message) error {
	uid := m.Data["workspace"]
	r.mu.Lock()
	over := r.quotaDay[uid] == r.day()
	r.mu.Unlock()
	if over {
		return ErrQuota
	}
	err := r.send(ctx, m)
	if errors.Is(err, ErrQuota) {
		r.mu.Lock()
		if day := r.day(); r.quotaDay[uid] != day {
			if r.quotaDay == nil {
				r.quotaDay = map[string]string{}
			}
			r.quotaDay[uid] = day
			slog.Warn("push relay quota is used up, no pushes until tomorrow (UTC)", "workspace", uid)
		}
		r.mu.Unlock()
	}
	return err
}

func (r *Relay) send(ctx context.Context, m Message) error {
	body, _ := json.Marshal(m)
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(r.URL, "/")+"/v1/push", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+m.RelaySecret)
	resp, err := r.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// read to the end, so the connection is used again
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusGone:
		return ErrBadToken
	case http.StatusTooManyRequests:
		return ErrQuota
	case http.StatusForbidden:
		return errors.New("push relay: the relay secret does not belong to this workspace's uid")
	case http.StatusServiceUnavailable:
		return fmt.Errorf("push relay: %s: %w", bytes.TrimSpace(b), ErrUnavailable)
	}
	return fmt.Errorf("push relay: %d %s", resp.StatusCode, bytes.TrimSpace(b))
}

// newPerIP is how many workspaces one ip (its /64 for IPv6) can push for in a
// day, so a made up secret per push does not get a fresh quota each time.
const newPerIP = 5

// RelayServer is the relay itself: it takes pushes from self-hosted servers and
// sends them with Budgie's keys. Nobody hands out keys: a workspace's uid is
// model.RelayUID of its secret, so only the server that has the secret can push
// in its name. It keeps no message and no secret, only counts per uid and per ip.
// ponytail: counts live in memory, so a restart gives everyone a fresh day
type RelayServer struct {
	Sender Sender
	Daily  int            // pushes per workspace per UTC day
	Quotas map[string]int // uid -> its own daily limit instead of Daily
	Now    func() time.Time

	mu     sync.Mutex
	day    string
	used   map[string]int // uid -> pushes today
	joined map[string]int // network -> uids it pushed for today
}

func (s *RelayServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/push" {
		http.NotFound(w, r)
		return
	}
	var m Message
	// unknown fields too: a server that still sends title or body is told so
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil || !relayable(m) {
		http.Error(w, "bad push", http.StatusBadRequest)
		return
	}
	secret, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if len(secret) < 32 || len(secret) > 256 {
		http.Error(w, "no relay secret", http.StatusUnauthorized)
		return
	}
	uid := m.Data["workspace"]
	if subtle.ConstantTimeCompare([]byte(uid), []byte(model.RelayUID(secret))) != 1 {
		http.Error(w, "the secret is not this workspace's", http.StatusForbidden)
		return
	}
	ip, _ := httpx.ClientIP(r)
	switch s.take(uid, httpx.Network(ip)) {
	case errNetwork:
		// not 429: another server behind the same ip must not stop its pushes for the day
		http.Error(w, errNetwork.Error(), http.StatusServiceUnavailable)
		return
	case ErrQuota:
		http.Error(w, ErrQuota.Error(), http.StatusTooManyRequests)
		return
	}
	err := s.Sender.Send(r.Context(), m)
	if err != nil && !errors.Is(err, ErrBadToken) {
		// an http error carries the request url, and an APNs url has the device token
		var ue *url.Error
		if errors.As(err, &ue) {
			err = fmt.Errorf("%s: %w", ue.Op, ue.Err)
		}
		slog.Warn("relayed push failed", "platform", m.Platform, "err", err)
	}
	// only a category goes back: the details can name the relay's own project and keys
	switch {
	case errors.Is(err, ErrBadToken):
		w.WriteHeader(http.StatusGone)
	case errors.Is(err, ErrUnavailable):
		http.Error(w, "push service unavailable", http.StatusServiceUnavailable)
	case err != nil:
		http.Error(w, "push rejected", http.StatusBadGateway)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// newDay starts today's counts; s.mu is held.
func (s *RelayServer) newDay() {
	if day := s.Now().UTC().Format(time.DateOnly); day != s.day {
		s.day, s.used, s.joined = day, map[string]int{}, map[string]int{}
	}
}

var errNetwork = errors.New("too many workspaces from this network today")

// take counts one push for uid if it fits in today's quota. A uid new today
// counts for the sender's network too, at most newPerIP of them.
func (s *RelayServer) take(uid, network string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.newDay()
	limit, ok := s.Quotas[uid]
	if !ok {
		limit = s.Daily
	}
	n, seen := s.used[uid]
	if n >= limit {
		return ErrQuota
	}
	if !seen {
		if s.joined[network] >= newPerIP {
			return errNetwork
		}
		s.joined[network]++
	}
	s.used[uid] = n + 1
	return nil
}

// relayable: any server's push goes out with Budgie's APNs and FCM keys. The
// token goes into the APNs url path and Data into the payload, so both are narrow.
func relayable(m Message) bool {
	var chars string
	switch m.Platform {
	case "ios":
		chars = "0123456789abcdefABCDEF"
	case "android":
		chars = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-_:"
	default:
		return false
	}
	if m.Token == "" || len(m.Token) > 4096 || strings.Trim(m.Token, chars) != "" {
		return false
	}
	// the uid the secret proves; the server makes it as 32 lower case hex
	if uid := m.Data["workspace"]; len(uid) != 32 || strings.Trim(uid, "0123456789abcdef") != "" {
		return false
	}
	for k, v := range m.Data {
		switch k {
		case "workspace", "channel_id", "message_id", "root_id":
		case "kind":
			if v != "digest" {
				return false
			}
		case "count":
			if v == "" || len(v) > 6 || strings.Trim(v, "0123456789") != "" {
				return false
			}
		default:
			return false // no aps, clear, title or other reserved keys
		}
	}
	return true
}
