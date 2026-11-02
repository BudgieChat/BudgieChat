package server

import (
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/internal/mail/mailtest"
)

func TestTestMail(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)

	if code, out := call(t, srv, "POST", "/api/admin/mail/test", admin, nil); code != 400 || out["error"] != "smtp_not_set" {
		t.Fatalf("without smtp: %d %v", code, out)
	}

	smtp := mailtest.New(t)
	code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{
		"smtp.host": smtp.Host, "smtp.port": smtp.Port, "smtp.from": "budgie@example.com", "smtp.password": "app password",
	})
	if code != 200 {
		t.Fatalf("save smtp: %d %v", code, out)
	}
	// the list says a password is set, never what it is
	for _, s := range out["settings"].([]any) {
		if s := s.(map[string]any); s["key"] == "smtp.password" && (s["value"] != "" || s["set"] != true || s["secret"] != true) {
			t.Errorf("password in the list: %v", s)
		}
	}

	if code, out := call(t, srv, "POST", "/api/admin/mail/test", admin, nil); code != 200 || out["to"] != "Ada@example.com" {
		t.Fatalf("test mail: %d %v", code, out)
	}
	if m := <-smtp.Mails; !strings.Contains(m, "To: Ada@example.com") || !strings.Contains(m, "Subject: Budgie test mail") {
		t.Errorf("mail: %s", m)
	}

	smtp.Reject("550 5.1.1 no such user")
	if code, out := call(t, srv, "POST", "/api/admin/mail/test", admin, nil); code != 502 || !strings.Contains(out["message"].(string), "no such user") {
		t.Errorf("rejected: %d %v", code, out)
	}
}
