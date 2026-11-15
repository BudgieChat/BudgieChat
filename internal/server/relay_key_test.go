package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/push"
)

const testRelayKey = "bdg_ABCDEFGHIJKLMNOPQRSTUVWXYZ"

func TestRelayKeyIsNeverShown(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"push.relay_key": testRelayKey})
	if code != 200 {
		t.Fatalf("save: %d %v", code, out)
	}
	check := func(out map[string]any) {
		t.Helper()
		b, _ := json.Marshal(out)
		if strings.Contains(string(b), testRelayKey) {
			t.Fatalf("the key is in the answer: %s", b)
		}
		found := false
		for _, s := range out["settings"].([]any) {
			if s := s.(map[string]any); s["key"] == "push.relay_key" {
				found = true
				if s["value"] != "" || s["set"] != true || s["secret"] != true || s["last4"] != "WXYZ" {
					t.Errorf("listed as %v", s)
				}
			} else if s["last4"] != nil {
				t.Errorf("%v shows its end", s)
			}
		}
		if !found {
			t.Fatal("not listed")
		}
	}
	check(out)
	code, out = call(t, srv, "GET", "/api/admin/settings", admin, nil)
	if code != 200 {
		t.Fatalf("list: %d", code)
	}
	check(out)
	// a removed key shows no end
	if code, out = call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"push.relay_key": ""}); code != 200 {
		t.Fatalf("remove: %d", code)
	}
	for _, s := range out["settings"].([]any) {
		if s := s.(map[string]any); s["key"] == "push.relay_key" && (s["set"] == true || s["last4"] != nil) {
			t.Errorf("after remove: %v", s)
		}
	}
}

func TestPushUsageForTheAdmin(t *testing.T) {
	t.Parallel()
	var gotAuth, gotSecret string
	status := http.StatusOK
	relaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotSecret = r.Header.Get("Authorization"), r.Header.Get("X-Relay-Secret")
		w.WriteHeader(status)
		if status == http.StatusOK {
			w.Write([]byte(`{"plan":"free","month":"2026-11","used":12,"limit":10000}`))
		}
	}))
	defer relaySrv.Close()
	relay, err := push.NewRelay(relaySrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	srv, db := newServerWith(t, relay)
	admin := setup(t, srv)

	code, out := call(t, srv, "GET", "/api/admin/push", admin, nil)
	if code != 200 || out["relay"] != true || out["key_set"] != false || out["usage"] != nil {
		t.Fatalf("no key: %d %v", code, out)
	}
	if gotAuth != "" {
		t.Fatal("asked the relay without a key")
	}
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"push.relay_key": testRelayKey})
	code, out = call(t, srv, "GET", "/api/admin/push", admin, nil)
	u, _ := out["usage"].(map[string]any)
	if code != 200 || out["key_set"] != true || u["used"] != float64(12) || u["limit"] != float64(10000) || u["plan"] != "free" {
		t.Fatalf("usage: %d %v", code, out)
	}
	var secret string
	if err := db.DB().QueryRow("SELECT relay_secret FROM workspaces").Scan(&secret); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer "+testRelayKey || gotSecret != secret {
		t.Fatalf("headers: %q %q", gotAuth, gotSecret)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), secret) || strings.Contains(string(b), testRelayKey) {
		t.Fatalf("a secret in the answer: %s", b)
	}
	// the relay says no: the admin hears why, and no secret comes along
	status = http.StatusUnauthorized
	code, out = call(t, srv, "GET", "/api/admin/push", admin, nil)
	b, _ = json.Marshal(out)
	if code != http.StatusBadGateway || out["error"] != "relay_failed" || strings.Contains(string(b), secret) || strings.Contains(string(b), testRelayKey) {
		t.Fatalf("relay says no: %d %s", code, b)
	}
}

func TestPushUsageWithoutTheRelay(t *testing.T) {
	t.Parallel()
	srv, _ := newServerWith(t, push.Log{})
	admin := setup(t, srv)
	if code, out := call(t, srv, "GET", "/api/admin/push", admin, nil); code != 200 || out["relay"] != false {
		t.Fatalf("%d %v", code, out)
	}
}

func TestPushUsageIsForAdminsOnly(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	if code, _ := call(t, srv, "GET", "/api/admin/push", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", code)
	}
	member, _ := join(t, srv, admin, "bob@example.com")
	if code, _ := call(t, srv, "GET", "/api/admin/push", member, nil); code != http.StatusForbidden {
		t.Fatalf("member: %d", code)
	}
	if code, out := call(t, srv, "GET", "/api/admin/settings", member, nil); code != http.StatusForbidden {
		t.Fatalf("member sees settings: %d %v", code, out)
	}
}
