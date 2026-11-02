package notify

import (
	"time"

	"github.com/budgiechat/budgiechat/model"
)

// Focus is Pro's focus rule for a dnd that began at since: quiet says
// notifications wait at now, until is when this phase ends. nil when focus
// mode is off in the workspace.
type Focus func(since, now time.Time) (quiet bool, until time.Time)

// Quiet is what a user's dnd does to a notification at a moment.
type Quiet int

const (
	Loud Quiet = iota // no dnd, or a focus break
	Mute              // plain dnd: the notification is dropped
	Hush              // a quiet focus phase: it waits for the break
)

// QuietAt says what d does at now, and for Hush when the break starts. A focus
// dnd without focus (no Pro, or the license ended) is plain dnd.
func QuietAt(d *model.DND, now time.Time, focus Focus) (Quiet, time.Time) {
	if d == nil || (d.Until != nil && !d.Until.After(now)) {
		return Loud, time.Time{}
	}
	if !d.Focus || focus == nil {
		return Mute, time.Time{}
	}
	quiet, until := focus(d.Since, now)
	if !quiet {
		return Loud, time.Time{}
	}
	// the dnd may end before the break; the digest goes then
	if d.Until != nil && d.Until.Before(until) {
		until = *d.Until
	}
	return Hush, until
}
