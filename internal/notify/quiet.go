package notify

import (
	"time"

	"github.com/budgiechat/budgiechat/model"
)

// Rule is a Pro dnd mode's rule for a dnd that began at since: quiet says
// notifications wait at now, until is when this phase ends. nil for plain
// dnd, or a mode that is off in the workspace.
type Rule = func(since, now time.Time) (quiet bool, until time.Time)

// Quiet is what a user's dnd does to a notification at a moment.
type Quiet int

const (
	Loud Quiet = iota // no dnd, or a dnd mode's break
	Mute              // plain dnd: the notification is dropped
	Hush              // a dnd mode's quiet phase: it waits for the break
)

// QuietAt says what d does at now, and for Hush when the break starts. rule
// is the rule of d's mode; a dnd without one is plain dnd.
func QuietAt(d *model.DND, now time.Time, rule Rule) (Quiet, time.Time) {
	if d == nil || (d.Until != nil && !d.Until.After(now)) {
		return Loud, time.Time{}
	}
	if rule == nil {
		return Mute, time.Time{}
	}
	quiet, until := rule(d.Since, now)
	if !quiet {
		return Loud, time.Time{}
	}
	// the dnd may end before the break; the digest goes then
	if d.Until != nil && d.Until.Before(until) {
		until = *d.Until
	}
	return Hush, until
}
