package push

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

var ErrQuota = errors.New("push relay quota is used up for today")

// Relay sends through the Budgie push relay. Self-hosted servers need it because
// the store apps are signed with Budgie's APNs and FCM keys.
type Relay struct {
	URL    string
	Key    string // PUSH_RELAY_KEY
	Client *http.Client
}

func (r Relay) Send(ctx context.Context, m Message) error {
	body, _ := json.Marshal(m)
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(r.URL, "/")+"/v1/push", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.Key)
	resp, err := r.Client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusGone:
		return ErrBadToken
	case http.StatusTooManyRequests:
		return ErrQuota
	}
	return fmt.Errorf("push relay: %d", resp.StatusCode)
}

// RelayServer is the relay itself: it takes pushes from self-hosted servers and
// sends them with Budgie's keys. It keeps no message, only a count per key.
// ponytail: counts live in memory, so a restart gives everyone a fresh day
type RelayServer struct {
	Sender Sender
	Quotas map[string]int // relay key -> pushes per day (UTC)
	Now    func() time.Time

	mu   sync.Mutex
	day  string
	used map[string]int
}

func (s *RelayServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/push" {
		http.NotFound(w, r)
		return
	}
	key, ok := s.key(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if !ok {
		http.Error(w, "unknown relay key", http.StatusUnauthorized)
		return
	}
	var m Message
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&m); err != nil {
		http.Error(w, "bad push", http.StatusBadRequest)
		return
	}
	if !s.take(key) {
		http.Error(w, ErrQuota.Error(), http.StatusTooManyRequests)
		return
	}
	err := s.Sender.Send(r.Context(), m)
	switch {
	case errors.Is(err, ErrBadToken):
		w.WriteHeader(http.StatusGone)
	case err != nil:
		http.Error(w, "push failed", http.StatusBadGateway)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// key finds the configured key that matches, in constant time.
func (s *RelayServer) key(got string) (string, bool) {
	g := sha256.Sum256([]byte(got))
	for k := range s.Quotas {
		h := sha256.Sum256([]byte(k))
		if subtle.ConstantTimeCompare(g[:], h[:]) == 1 {
			return k, true
		}
	}
	return "", false
}

// take counts one push for key and says if it fits in today's quota.
func (s *RelayServer) take(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if day := s.Now().UTC().Format(time.DateOnly); day != s.day {
		s.day, s.used = day, map[string]int{}
	}
	if s.used[key] >= s.Quotas[key] {
		return false
	}
	s.used[key]++
	return true
}
