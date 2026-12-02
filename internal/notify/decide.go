package notify

import "time"

// JobState is what the worker knows about a due job.
type JobState struct {
	Read        bool // the user read up to the job's last message, or left the channel or thread
	Deleted     bool // the last message is deleted
	Deactivated bool
	Urgent      bool  // goes through dnd
	Held        bool  // kept back by a dnd mode's quiet phase for the digest
	Quiet       Quiet // what the user's dnd does now
	CreatedAt   time.Time
}

type Action int

const (
	Drop   Action = iota // the job is done without a push
	Wait                 // the user is at a device; look again after Recheck
	Send                 // push to the phones
	Hold                 // a dnd mode's quiet phase; look again at the break
	Digest               // a dnd mode's break: goes in the user's one "N unread" notification
)

// Decide is the worker's choice for one due job.
func Decide(j JobState, active bool, now time.Time, ttl time.Duration) Action {
	switch {
	case j.Read, j.Deleted, j.Deactivated:
		return Drop
	case now.Sub(j.CreatedAt) > ttl:
		return Drop
	case j.Urgent:
		// through dnd
	case j.Quiet == Mute && !j.Held:
		return Drop
	case j.Quiet == Hush:
		return Hold
	case j.Held:
		// a break, or the mode turned into plain dnd: what waited shows once
		return Digest
	}
	if active {
		return Wait
	}
	return Send
}
