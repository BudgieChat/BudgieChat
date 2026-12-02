package license

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/pro"
)

// fakePro takes "ok|<uid>|<features>|<expires, RFC 3339>" as a signed license.
type fakePro struct{}

func (fakePro) Verify(file []byte, uid string) (pro.License, error) {
	p := strings.Split(string(file), "|")
	if len(p) != 4 || p[0] != "ok" {
		return pro.License{}, errors.New("not signed")
	}
	if p[1] != uid {
		return pro.License{}, errors.New("another workspace")
	}
	end, _ := time.Parse(time.RFC3339, p[3])
	return pro.License{Workspace: uid, Plan: "pro", Features: strings.Split(p[2], ","), ExpiresAt: end}, nil
}

func (fakePro) Routes(pro.Host) map[string]http.HandlerFunc { return nil }

func (fakePro) Migrations() fs.FS { return nil }

func (fakePro) DNDModes() map[string]pro.DNDMode {
	return map[string]pro.DNDMode{"focus": {Feature: "focus_mode",
		Quiet: func(since, now time.Time) (bool, time.Time) { return true, now.Add(time.Minute) }}}
}

func TestDNDRule(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	ws, _ := testdb.Seed(t, db)
	w, _ := db.Workspaces().Get(ctx, ws)
	end := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	db.Workspaces().SetLicense(ctx, ws, "ok|"+w.UID+"|focus_mode|"+end.Format(time.RFC3339))
	s, err := Load(ctx, db, fakePro{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return end.Add(-time.Hour) }
	for _, tt := range []struct {
		dnd  *model.DND
		rule bool
	}{
		{nil, false},
		{&model.DND{}, false},
		{&model.DND{Mode: "focus"}, true},
		{&model.DND{Mode: "meeting"}, false}, // the module has no such mode
	} {
		if got := s.DNDRule(ws, tt.dnd) != nil; got != tt.rule {
			t.Errorf("%+v: rule %v", tt.dnd, got)
		}
	}
	s.now = func() time.Time { return end.Add(Grace) }
	if s.DNDRule(ws, &model.DND{Mode: "focus"}) != nil {
		t.Error("rule after the license ended")
	}
	if open, _ := Load(ctx, db, nil, nil); open.DNDRule(ws, &model.DND{Mode: "focus"}) != nil {
		t.Error("rule in the open source build")
	}
}

func TestOnAndGrace(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	ws, _ := testdb.Seed(t, db)
	w, _ := db.Workspaces().Get(ctx, ws)
	end := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	db.Workspaces().SetLicense(ctx, ws, "ok|"+w.UID+"|focus_mode|"+end.Format(time.RFC3339))

	// the open source build loads nothing
	if s, err := Load(ctx, db, nil, nil); err != nil || s.Built() || s.On(ws, "focus_mode") || s.Info(ws) != nil {
		t.Fatalf("without pro: %v", err)
	}
	s, err := Load(ctx, db, fakePro{}, realtime.NewHub(nil, nil))
	if err != nil || !s.Built() {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		now     time.Time
		feature string
		on      bool
	}{
		{end.Add(-time.Hour), "focus_mode", true},
		{end.Add(-time.Hour), "sso", false},
		{end.Add(Grace - time.Minute), "focus_mode", true},
		{end.Add(Grace), "focus_mode", false},
	} {
		s.now = func() time.Time { return tt.now }
		if got := s.On(ws, tt.feature); got != tt.on {
			t.Errorf("%v %s: %v", tt.now, tt.feature, got)
		}
	}
	s.now = func() time.Time { return end.Add(Grace) }
	if i := s.Info(ws); i == nil || i.On || !i.GraceUntil.Equal(end.Add(Grace)) || i.Plan != "pro" {
		t.Fatalf("info: %+v", i)
	}

	// a file that no longer checks out is skipped, the server still starts
	db.Workspaces().SetLicense(ctx, ws, "tampered")
	if s, err := Load(ctx, db, fakePro{}, nil); err != nil || s.Info(ws) != nil {
		t.Fatalf("bad file: %v", err)
	}
}
