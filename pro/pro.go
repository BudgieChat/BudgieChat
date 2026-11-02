// Package pro is where Budgie's closed Pro module plugs in. A build with the
// pro tag imports it (cmd/chat/pro.go) and its init calls Register. The open
// source build never does: Get is nil, no license loads and Pro stays off.
package pro

import (
	"errors"
	"net/http"
	"time"

	"github.com/budgiechat/budgiechat/model"
)

// ErrKeysChanged: an envelope's kid for a member is not their newest one; the
// client reads the members' keys again and seals the message again.
var ErrKeysChanged = errors.New("a member's key changed")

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

	// Check reads the envelope of an encrypted dm message or edit from sender.
	// kids is the newest kid of every member with a key. It returns the
	// envelope to store, without its keys, and the keys. The server does not
	// check the signature: clients do, it cannot forge one anyway.
	Check(env []byte, sender int64, kids map[int64]int64) (stored string, keys []model.MessageKey, err error)

	// Focus is focus mode's rule for a do not disturb that began at since:
	// quiet says notifications wait at now, until is when this phase ends.
	Focus(since, now time.Time) (quiet bool, until time.Time)

	// Routes are the module's endpoints by mux pattern, like "POST /api/x/{id}".
	// The server puts each behind its login check.
	Routes(h Host) map[string]http.HandlerFunc
}

var registered Pro

// Register is for the closed module's init.
func Register(p Pro) { registered = p }

// Get is the registered module, nil in the open source build.
func Get() Pro { return registered }
