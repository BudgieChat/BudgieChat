package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

// Bad input gets a clean 400 or 404 from every endpoint, never a 500.
func TestBadInput(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	msg := send(t, srv, admin, general, "hi")["id"].(string)
	do := func(method, path, body string) (int, map[string]any) {
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader([]byte(body)))
		req.Header.Set("Authorization", "Bearer "+admin)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	jsonRoutes := [][2]string{
		{"POST", "/api/login"}, {"POST", "/api/invites"}, {"POST", "/api/invites/x/accept"},
		{"PATCH", "/api/me"}, {"PUT", "/api/me/push-token"}, {"POST", "/api/me/password"}, {"POST", "/api/me/keys"},
		{"POST", "/api/prelogin"}, {"POST", "/api/reset/x"},
		{"POST", "/api/channels"}, {"POST", "/api/channels/" + general + "/members"}, {"PATCH", "/api/channels/" + general + "/prefs"},
		{"POST", "/api/dms"}, {"POST", "/api/channels/" + general + "/messages"}, {"PATCH", "/api/messages/" + msg},
		{"POST", "/api/channels/" + general + "/read"}, {"POST", "/api/threads/" + msg + "/read"}, {"PATCH", "/api/admin/settings"}, {"PUT", "/api/admin/license"},
	}
	for _, r := range jsonRoutes {
		if code, out := do(r[0], r[1], "{"); code != 400 || out["error"] != "bad_request" {
			t.Errorf("%s %s with broken json: %d %v", r[0], r[1], code, out)
		}
	}

	idRoutes := [][2]string{
		{"POST", "/api/channels/x/join"}, {"POST", "/api/channels/x/leave"}, {"POST", "/api/channels/x/members"},
		{"DELETE", "/api/channels/x/members/1"}, {"DELETE", "/api/channels/" + general + "/members/x"},
		{"PATCH", "/api/channels/x/prefs"}, {"GET", "/api/channels/x/messages"}, {"POST", "/api/channels/x/messages"},
		{"GET", "/api/messages/x/replies"}, {"PATCH", "/api/messages/x"}, {"DELETE", "/api/messages/x"},
		{"PUT", "/api/messages/x/reactions/y"}, {"POST", "/api/channels/x/read"}, {"POST", "/api/threads/x/read"},
		{"GET", "/api/files/x"}, {"POST", "/api/users/x/deactivate"}, {"POST", "/api/users/x/reset-link"},
	}
	for _, r := range idRoutes {
		if code, out := do(r[0], r[1], "{}"); code != 404 || out["error"] != "not_found" {
			t.Errorf("%s %s with a bad id: %d %v", r[0], r[1], code, out)
		}
	}
}
