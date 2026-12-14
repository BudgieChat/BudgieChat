// Package protest runs a real server with a Pro module, for the module's own
// tests: they live in another repo and cannot reach the server's internals.
package protest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/server"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/pro"
	"github.com/budgiechat/budgiechat/push"
	"github.com/budgiechat/budgiechat/store"
)

const setupCode = "ABCDEFGH2345"

// Server is a test server on an empty database with the module's migrations.
// Its workspace has a license for the features New got: the module's own
// license check is not under test here.
type Server struct {
	*httptest.Server
	Store store.Store
	t     testing.TB
}

// licensed takes any license file as good, for its features.
type licensed struct {
	pro.Pro
	features []string
}

func (l licensed) Verify(_ []byte, uid string) (pro.License, error) {
	return pro.License{Workspace: uid, Plan: "pro", Features: l.features,
		ExpiresAt: time.Now().Add(365 * 24 * time.Hour)}, nil
}

func New(t testing.TB, p pro.Pro, features ...string) *Server {
	t.Helper()
	db := testdb.NewPro(t, p.Migrations())
	st, err := settings.Load(context.Background(), auth.Guard(db))
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(db, func(int64) int { return 90 })
	hub := realtime.NewHub(a.Seen, func(int64) time.Duration { return time.Minute })
	srv := httptest.NewServer(server.New(server.Deps{Store: db, Settings: st, Auth: a, Hub: hub,
		Disk: file.Disk{Dir: t.TempDir()}, Push: push.Log{}, License: license.New(auth.Guard(db), licensed{p, features}, hub),
		SetupCode: setupCode}))
	t.Cleanup(srv.Close)
	return &Server{Server: srv, Store: db, t: t}
}

// Call sends a request with token and returns the status and the json answer.
func (s *Server) Call(method, path, token string, body any) (int, map[string]any) {
	s.t.Helper()
	var r *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	} else {
		r = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, s.URL+path, r)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.Client().Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// Bytes is base64 of n random bytes, the shape of keys and ciphertexts.
func Bytes(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func creds() map[string]any {
	return map[string]any{"auth_key": Bytes(32), "salt": Bytes(16),
		"key": map[string]string{"box": Bytes(1216), "sign": Bytes(32), "locked": Bytes(136), "recovery_locked": Bytes(136)}}
}

var device = map[string]string{"platform": "macos", "name": "test"}

// Setup makes the workspace with its licence and returns the admin's token and id.
func (s *Server) Setup() (token, id string) {
	s.t.Helper()
	body := creds()
	for k, v := range map[string]any{"workspace_name": "W", "email": "admin@x.co", "display_name": "Admin", "nick": "ann",
		"device": device, "setup_code": setupCode} {
		body[k] = v
	}
	code, out := s.Call("POST", "/api/setup", "", body)
	if code != 201 {
		s.t.Fatalf("setup: %d %v", code, out)
	}
	token, id = out["token"].(string), out["user"].(map[string]any)["id"].(string)
	if code, out := s.Call("PUT", "/api/admin/license", token, map[string]any{"license": "any"}); code != 200 {
		s.t.Fatalf("license: %d %v", code, out)
	}
	// no write limit: tests send in bursts
	s.Call("PATCH", "/api/admin/settings", token, map[string]any{"write.burst": 1000, "write.per_min": 6000})
	return token, id
}

// Join invites someone and returns their token and id.
func (s *Server) Join(admin, email string) (token, id string) {
	s.t.Helper()
	_, inv := s.Call("POST", "/api/invites", admin, map[string]any{})
	body := creds()
	body["email"], body["display_name"], body["nick"], body["device"] = email, email, nickOf(email), device
	code, out := s.Call("POST", "/api/invites/"+inv["token"].(string)+"/accept", "", body)
	if code != 201 {
		s.t.Fatalf("join: %d %v", code, out)
	}
	return out["token"].(string), out["user"].(map[string]any)["id"].(string)
}

// Reset sets a new password for id with an admin's link and returns the new
// session; the user gets a new key pair.
func (s *Server) Reset(admin, id string) string {
	s.t.Helper()
	_, link := s.Call("POST", "/api/users/"+id+"/reset-link", admin, nil)
	body := creds()
	body["device"] = device
	code, out := s.Call("POST", "/api/reset/"+link["token"].(string), "", body)
	if code != 200 {
		s.t.Fatalf("reset: %d %v", code, out)
	}
	return out["token"].(string)
}

// Kid is the newest kid of a user.
func (s *Server) Kid(token, id string) string {
	s.t.Helper()
	_, out := s.Call("GET", "/api/users", token, nil)
	for _, u := range out["users"].([]any) {
		if u := u.(map[string]any); u["id"] == id {
			return u["key"].(map[string]any)["kid"].(string)
		}
	}
	s.t.Fatalf("no key for %s", id)
	return ""
}

// nickOf is a nick that stays the same for an email and differs between emails.
func nickOf(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	return "u" + hex.EncodeToString(sum[:5])
}
