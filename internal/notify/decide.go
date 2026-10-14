package notify

import "time"

// JobState is what the worker knows about a due job.
type JobState struct {
	Read        bool // the user read up to the job's last message, or left the channel or thread
	Deleted     bool // the last message is deleted
	Deactivated bool
	DNDUntil    *time.Time
	CreatedAt   time.Time
}

type Action int

const (
	Drop Action = iota // the job is done without a push
	Wait               // the user is at a device; look again after Recheck
	Send               // push to the phones
)

// Decide is the worker's choice for one due job.
func Decide(j JobState, active bool, now time.Time, ttl time.Duration) Action {
	switch {
	case j.Read, j.Deleted, j.Deactivated:
		return Drop
	case j.DNDUntil != nil && j.DNDUntil.After(now):
		return Drop
	case now.Sub(j.CreatedAt) > ttl:
		return Drop
	case active:
		return Wait
	}
	return Send
}
