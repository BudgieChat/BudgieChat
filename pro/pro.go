// Package pro is where Budgie's closed Pro module plugs in. A build with the
// pro tag imports it (cmd/chat/pro.go) and its init calls Register. The open
// source build never does: Get is nil, no license loads and Pro stays off.
package pro

import (
	"io/fs"
	"net/http"
	"time"
)

// License is a license file once its signature checked out.
type License struct {
	Workspace string    `json:"workspace"` // the uid it is for
	Customer  string    `json:"customer"`
	Plan      string    `json:"plan"`
	Features  []string  `json:"features"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Pro is what the closed module does for the server.
type Pro interface {
	// Verify checks a license file Budgie signed, and that it is for the workspace uid.
	// It does not look at the dates; the server does, with a grace period.
	Verify(file []byte, uid string) (License, error)

	// DNDModes are the do not disturb modes the module adds, by the name clients send.
	// The server knows only plain dnd, mode "".
	DNDModes() map[string]DNDMode

	// Routes are the module's endpoints by mux pattern, like "POST /api/x/{id}".
	// The server puts each behind its login check.
	Routes(h Host) map[string]http.HandlerFunc

	// Migrations are the module's *.sql files, applied after the server's own in
	// name order; nil for none. They make only pro_ tables, which the module
	// reaches with Store.SQL and the open build never touches.
	Migrations() fs.FS
}

// DNDMode is a do not disturb with quiet phases and breaks. Notifications of a
// quiet phase wait and go out as one "N unread" when the break starts. Without
// the license feature the mode works as plain dnd.
type DNDMode struct {
	Feature string
	// Quiet is the rule for a dnd that began at since: quiet says notifications
	// wait at now, until is when this phase ends.
	Quiet func(since, now time.Time) (quiet bool, until time.Time)
}

var registered Pro

// Register is for the closed module's init.
func Register(p Pro) { registered = p }

// Get is the registered module, nil in the open source build.
func Get() Pro { return registered }
