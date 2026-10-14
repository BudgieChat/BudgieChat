package notify

import (
	"testing"
	"time"
)

func TestEligible(t *testing.T) {
	now := time.Now()
	later, earlier := now.Add(time.Hour), now.Add(-time.Hour)
	channelMsg := Message{SenderID: 1}
	dm := Message{SenderID: 1, DM: true}
	reply := Message{SenderID: 1, Reply: true}
	dmReply := Message{SenderID: 1, DM: true, Reply: true}
	r := func(level string) Recipient { return Recipient{UserID: 2, NotifyLevel: level} }
	with := func(rc Recipient, f func(*Recipient)) Recipient { f(&rc); return rc }

	tests := []struct {
		name string
		m    Message
		r    Recipient
		want bool
	}{
		{"the sender", channelMsg, Recipient{UserID: 1, NotifyLevel: "all"}, false},
		{"deactivated", dm, with(r("all"), func(x *Recipient) { x.Deactivated = true }), false},
		{"muted channel, even with a mention", channelMsg, with(r("all"), func(x *Recipient) { x.Muted, x.Mentioned = true, true }), false},
		{"muted dm", dm, with(r("all"), func(x *Recipient) { x.Muted = true }), false},
		{"dnd now", dm, with(r("all"), func(x *Recipient) { x.DNDUntil = &later }), false},
		{"dnd ended", dm, with(r("all"), func(x *Recipient) { x.DNDUntil = &earlier }), true},

		{"dm, level all", dm, r("all"), true},
		{"dm, level mentions", dm, r("mentions"), true},
		{"dm, level none", dm, r("none"), false},
		{"reply in a dm follows dm rules", dmReply, r("all"), true},

		{"reply, follows", reply, with(r("none"), func(x *Recipient) { x.Follows = true }), true},
		{"reply, mentioned", reply, with(r("mentions"), func(x *Recipient) { x.Mentioned = true }), true},
		{"reply, not following, level all", reply, r("all"), false},

		{"channel, level all", channelMsg, r("all"), true},
		{"channel, level mentions, no mention", channelMsg, r("mentions"), false},
		{"channel, level mentions, mentioned", channelMsg, with(r("mentions"), func(x *Recipient) { x.Mentioned = true }), true},
		{"channel, level none, mentioned", channelMsg, with(r("none"), func(x *Recipient) { x.Mentioned = true }), false},
		{"channel, unknown level", channelMsg, r("loud"), false},
	}
	for _, tt := range tests {
		if got := Eligible(tt.m, tt.r, now); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}
