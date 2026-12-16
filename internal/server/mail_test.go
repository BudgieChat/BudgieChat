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

// with smtp set, an invite with an email and a reset link go out by mail too;
// the admin gets the link either way, also when the mail fails.
func TestLinksAreMailed(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	invite := map[string]any{"email": "bob@example.com"}

	if code, out := call(t, srv, "POST", "/api/invites", admin, invite); code != 201 || out["mailed"] != nil {
		t.Fatalf("without smtp: %d %v", code, out)
	}

	smtp := mailtest.New(t)
	if code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{
		"smtp.host": smtp.Host, "smtp.port": smtp.Port, "smtp.from": "budgie@example.com",
	}); code != 200 {
		t.Fatalf("save smtp: %d %v", code, out)
	}

	code, out := call(t, srv, "POST", "/api/invites", admin, invite)
	if code != 201 || out["mailed"] != true {
		t.Fatalf("invite: %d %v", code, out)
	}
	m := <-smtp.Mails
	if !strings.Contains(m, "To: bob@example.com") || !strings.Contains(m, srv.URL+"/invite/"+out["token"].(string)) ||
		!strings.Contains(m, "Ada invited you to Acme") {
		t.Errorf("invite mail: %s", m)
	}
	// no email, nobody to mail
	if code, out := call(t, srv, "POST", "/api/invites", admin, map[string]any{}); code != 201 || out["mailed"] != nil {
		t.Errorf("invite without email: %d %v", code, out)
	}

	code, out = call(t, srv, "POST", "/api/users/"+me["id"].(string)+"/reset-link", admin, nil)
	if code != 201 || out["mailed"] != true {
		t.Fatalf("reset link: %d %v", code, out)
	}
	if m := <-smtp.Mails; !strings.Contains(m, "To: Ada@example.com") || !strings.Contains(m, srv.URL+"/reset/"+out["token"].(string)) {
		t.Errorf("reset mail: %s", m)
	}

	smtp.Reject("550 5.1.1 no such user")
	code, out = call(t, srv, "POST", "/api/invites", admin, invite)
	if code != 201 || out["token"] == nil || out["mailed"] != false || !strings.Contains(out["mail_error"].(string), "no such user") {
		t.Errorf("rejected: %d %v", code, out)
	}
}
