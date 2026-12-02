package protest

import (
	"io/fs"
	"net/http"
	"testing"

	"github.com/budgiechat/budgiechat/pro"
)

// noPro is a module with no routes, enough for the setup.
type noPro struct{}

func (noPro) Verify([]byte, string) (pro.License, error)  { return pro.License{}, nil }
func (noPro) DNDModes() map[string]pro.DNDMode            { return nil }
func (noPro) Routes(pro.Host) map[string]http.HandlerFunc { return nil }
func (noPro) Migrations() fs.FS                           { return nil }

// the Pro module's tests live in another repo; this keeps a broken setup here
// (a reserved nick, a changed route) from showing up only at release
func TestSetupAndJoin(t *testing.T) {
	s := New(t, noPro{})
	admin, adminID := s.Setup()
	token, id := s.Join(admin, "bea@x.co")
	if token == "" || id == "" || id == adminID {
		t.Fatalf("join: %q %q", token, id)
	}
	if s.Kid(token, id) == "" {
		t.Fatal("no kid")
	}
	if s.Reset(admin, id) == "" {
		t.Fatal("no session after reset")
	}
}
