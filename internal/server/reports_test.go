package server

import (
	"strings"
	"testing"
	"time"
)

func TestReports(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	eve, eveID := join(t, srv, admin, "eve@example.com")
	_, ivyID := joinAdmin(t, srv, admin, "ivy@example.com")
	ivy := logIn(t, srv, "ivy@example.com", "bob password")
	general := channels(t, srv, admin)["general"]["id"].(string)
	private := createChannel(t, srv, admin, "hush", "private")
	bad := send(t, srv, bob, general, "**nasty** words")["id"].(string)
	own := send(t, srv, eve, general, "mine")["id"].(string)
	hidden := send(t, srv, admin, private, "hidden")["id"].(string)
	dm := dmWith(t, srv, bob, eveID)
	sealed := send(t, srv, bob, dm, "")["id"].(string)
	ok := map[string]any{"reason": "harassment", "note": "please look", "text": "what eve typed"}

	for name, c := range map[string]struct {
		path, token string
		body        any
		code        int
	}{
		"no session":     {"/api/messages/" + bad + "/report", "", ok, 401},
		"no reason":      {"/api/messages/" + bad + "/report", eve, nil, 400},
		"unknown reason": {"/api/messages/" + bad + "/report", eve, map[string]any{"reason": "meh"}, 400},
		"long note":      {"/api/messages/" + bad + "/report", eve, map[string]any{"reason": "spam", "note": strings.Repeat("x", 1001)}, 400},
		"long text":      {"/api/messages/" + sealed + "/report", eve, map[string]any{"reason": "spam", "text": strings.Repeat("x", 20001)}, 400},
		"cannot read":    {"/api/messages/" + hidden + "/report", eve, ok, 404},
		"no such":        {"/api/messages/123/report", eve, ok, 404},
		"own message":    {"/api/messages/" + own + "/report", eve, ok, 400},
		"own account":    {"/api/users/" + eveID + "/report", eve, ok, 400},
		"unknown user":   {"/api/users/123/report", eve, ok, 404},
	} {
		if code, out := call(t, srv, "POST", c.path, c.token, c.body); code != c.code {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	if n := countRows(t, db, "SELECT count(*) FROM reports"); n != 0 {
		t.Fatalf("%d reports from refused requests", n)
	}
	// a fresh bucket for the reports that count
	eve = logIn(t, srv, "eve@example.com", "bob password")
	dee, _ := join(t, srv, admin, "dee@example.com")
	_ = dee

	report := func(token, path string, body any, want int) {
		t.Helper()
		if code, out := call(t, srv, "POST", path, token, body); code != want {
			t.Fatalf("%s: %d %v", path, code, out)
		}
	}
	report(dee, "/api/messages/"+bad+"/report", ok, 201)
	report(dee, "/api/messages/"+bad+"/report", ok, 200)
	report(bob, "/api/users/"+ivyID+"/report", map[string]any{"reason": "spam"}, 201)
	report(ivy, "/api/users/"+bobID+"/report", map[string]any{"reason": "other"}, 201)

	list := func(token, state string) []any {
		t.Helper()
		code, out := call(t, srv, "GET", "/api/admin/reports?state="+state, token, nil)
		if code != 200 {
			t.Fatalf("list: %d %v", code, out)
		}
		return out["reports"].([]any)
	}
	if got := list(admin, "open"); len(got) != 3 {
		t.Fatalf("admin sees %d", len(got))
	}
	// ivy is an admin, but not for what is about ivy
	got := list(ivy, "open")
	if len(got) != 2 {
		t.Fatalf("ivy sees %d", len(got))
	}
	r := got[1].(map[string]any)
	if r["text"] != "**nasty** words" || r["sealed"] != false || r["user_id"] != bobID || r["channel_name"] != "general" || r["note"] != "please look" {
		t.Fatalf("report: %v", r)
	}
	checkWire(t, "report", r, map[string]bool{})
	var aboutIvy string
	db.DB().QueryRow("SELECT CAST(id AS TEXT) FROM reports WHERE user_id = ?", ivyID).Scan(&aboutIvy)
	if code, _ := call(t, srv, "POST", "/api/admin/reports/"+aboutIvy+"/close", ivy, nil); code != 404 {
		t.Fatalf("closed a report about herself: %d", code)
	}
	_, ivyDM := budgie(t, srv, ivy)
	for _, m := range dmMessages(t, srv, ivy, ivyDM) {
		if strings.Contains(m["body"].(string), "nasty") || !strings.Contains(m["body"].(string), "New report") {
			t.Fatalf("bot: %v", m["body"])
		}
	}
	if n := len(dmMessages(t, srv, ivy, ivyDM)); n != 2 {
		t.Fatalf("ivy got %d bot messages", n)
	}

	// members and other workspaces see and do nothing
	other, _ := advOther(t, db)
	id := r["id"].(string)
	for _, c := range []struct{ method, path string }{{"GET", "/api/admin/reports"}, {"POST", "/api/admin/reports/" + id + "/close"}, {"DELETE", "/api/admin/reports/" + id + "/message"}} {
		if code, _ := call(t, srv, c.method, c.path, bob, nil); code != 403 {
			t.Errorf("member %s %s: %d", c.method, c.path, code)
		}
		if code, out := call(t, srv, c.method, c.path, other, nil); code != 404 && !(code == 200 && len(out["reports"].([]any)) == 0) {
			t.Errorf("other workspace %s %s: %d %v", c.method, c.path, code, out)
		}
	}

	if code, _ := call(t, srv, "DELETE", "/api/admin/reports/"+id+"/message", ivy, nil); code != 204 {
		t.Fatal(code)
	}
	if code, _ := call(t, srv, "POST", "/api/admin/reports/"+id+"/close", ivy, nil); code != 204 {
		t.Fatal(code)
	}
	closed := list(admin, "closed")
	if len(closed) != 1 || closed[0].(map[string]any)["message_deleted"] != true || closed[0].(map[string]any)["closed_by"] != ivyID {
		t.Fatalf("closed: %v", closed)
	}
	// its text goes after 30 days
	db.DB().Exec("UPDATE reports SET closed_at = ? WHERE id = ?", time.Now().Add(-31*24*time.Hour), id)
	jobs(t, srv)
	if len(list(admin, "closed")) != 0 {
		t.Fatal("the old report is still there")
	}
}

// The text of an encrypted message comes from the reporter and is marked so.
// The admin is not in the dm and can still delete that one message.
func TestReportEncrypted(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, _ := join(t, srv, admin, "bob@example.com")
	eve, eveID := join(t, srv, admin, "eve@example.com")
	dm := dmWith(t, srv, bob, eveID)
	sealed := send(t, srv, bob, dm, "")["id"].(string)
	if code, _ := call(t, srv, "DELETE", "/api/messages/"+sealed, admin, nil); code != 404 {
		t.Fatalf("without a report: %d", code)
	}
	if code, out := call(t, srv, "POST", "/api/messages/"+sealed+"/report", eve, map[string]any{"reason": "spam", "text": "<b>typed</b>"}); code != 201 {
		t.Fatalf("report: %d %v", code, out)
	}
	_, out := call(t, srv, "GET", "/api/admin/reports", admin, nil)
	r := out["reports"].([]any)[0].(map[string]any)
	if r["sealed"] != true || r["text"] != "<b>typed</b>" || r["channel_kind"] != "dm" || r["channel_name"] != nil {
		t.Fatalf("report: %v", r)
	}
	if code, _ := call(t, srv, "DELETE", "/api/admin/reports/"+r["id"].(string)+"/message", admin, nil); code != 204 {
		t.Fatal(code)
	}
	if m := dmMessages(t, srv, eve, dm); m[0]["deleted"] != true {
		t.Fatalf("dm: %v", m)
	}
	// the reporter leaves: the report stays, without them
	if code, _ := call(t, srv, "DELETE", "/api/me", eve, proof("bob password")); code != 202 {
		t.Fatal(code)
	}
	_, out = call(t, srv, "GET", "/api/admin/reports", admin, nil)
	if r := out["reports"].([]any)[0].(map[string]any); r["reporter_id"] != nil {
		t.Fatalf("reporter: %v", r)
	}
	// the reported one leaves: the report goes
	if code, _ := call(t, srv, "DELETE", "/api/me", bob, proof("bob password")); code != 202 {
		t.Fatal(code)
	}
	if _, out = call(t, srv, "GET", "/api/admin/reports", admin, nil); len(out["reports"].([]any)) != 0 {
		t.Fatalf("reports: %v", out)
	}
}

// Nobody could see a report about the only admin, so it is not taken.
func TestReportOnlyAdmin(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	if code, out := call(t, srv, "POST", "/api/users/"+myID(t, srv, admin)+"/report", bob, map[string]any{"reason": "spam"}); code != 409 || out["error"] != "no_reviewer" {
		t.Fatalf("%d %v", code, out)
	}
	for range 9 {
		call(t, srv, "POST", "/api/users/1/report", bob, map[string]any{"reason": "spam"})
	}
	if code, _ := call(t, srv, "POST", "/api/users/1/report", bob, map[string]any{"reason": "spam"}); code != 429 {
		t.Fatalf("11th report: %d", code)
	}
}
