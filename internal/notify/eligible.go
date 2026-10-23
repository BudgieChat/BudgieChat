// Package notify decides who gets a notification and on which device.
// Deciding is kept in pure functions; the caller brings the data and the time.
package notify

import (
	"time"

	"github.com/budgiechat/budgiechat/model"
)

// Message is what eligibility needs to know about a new message.
type Message struct {
	SenderID int64
	DM       bool // 1:1 or group dm
	Reply    bool // a thread reply
}

// Recipient is one member of the channel, as the message finds them.
type Recipient = model.Recipient

// Job is a push job to open or bump in the message transaction.
type Job = model.Job

// Eligible says if r should be notified about m. Unread counts change either way.
// A followed thread notifies whatever the channel's level, even none: following
// is its own choice. A mention in a reply makes you follow, so under none a
// mention notifies in a thread but not at the top.
func Eligible(m Message, r Recipient, now time.Time) bool {
	switch {
	case r.UserID == m.SenderID, r.Deactivated, r.Muted:
		return false
	case r.DNDUntil != nil && r.DNDUntil.After(now):
		return false
	case m.DM:
		return r.NotifyLevel != "none"
	case m.Reply:
		return r.Follows || r.Mentioned
	case r.NotifyLevel == "all":
		return true
	case r.NotifyLevel == "mentions":
		return r.Mentioned
	}
	return false
}
