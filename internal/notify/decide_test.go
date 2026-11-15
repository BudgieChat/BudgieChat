package notify

import (
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	now := time.Now()
	fresh := JobState{CreatedAt: now.Add(-time.Minute)}
	with := func(f func(*JobState)) JobState { j := fresh; f(&j); return j }
	ttl := 24 * time.Hour

	tests := []struct {
		name   string
		job    JobState
		active bool
		want   Action
	}{
		{"read on another device", with(func(j *JobState) { j.Read = true }), false, Drop},
		{"read while still at the desk", with(func(j *JobState) { j.Read = true }), true, Drop},
		{"message deleted", with(func(j *JobState) { j.Deleted = true }), false, Drop},
		{"user deactivated", with(func(j *JobState) { j.Deactivated = true }), false, Drop},
		{"plain dnd", with(func(j *JobState) { j.Quiet = Mute }), false, Drop},
		{"quiet focus phase", with(func(j *JobState) { j.Quiet = Hush }), false, Hold},
		{"quiet focus phase, at the desk", with(func(j *JobState) { j.Quiet = Hush }), true, Hold},
		{"held, now a break", with(func(j *JobState) { j.Held = true }), false, Digest},
		{"held, now a break, at the desk", with(func(j *JobState) { j.Held = true }), true, Digest},
		{"held, focus turned into plain dnd", with(func(j *JobState) { j.Held, j.Quiet = true, Mute }), false, Digest},
		{"urgent through plain dnd", with(func(j *JobState) { j.Urgent, j.Quiet = true, Mute }), false, Send},
		{"urgent through focus, at the desk", with(func(j *JobState) { j.Urgent, j.Quiet = true, Hush }), true, Wait},
		{"urgent but read", with(func(j *JobState) { j.Urgent, j.Read = true, true }), false, Drop},
		{"older than the ttl", with(func(j *JobState) { j.CreatedAt = now.Add(-25 * time.Hour) }), false, Drop},
		{"exactly the ttl old", with(func(j *JobState) { j.CreatedAt = now.Add(-ttl) }), false, Send},
		{"at the desk, not read", fresh, true, Wait},
		{"away, not read", fresh, false, Send},
	}
	for _, tt := range tests {
		if got := Decide(tt.job, tt.active, now, ttl); got != tt.want {
			t.Errorf("%s: got %d, want %d", tt.name, got, tt.want)
		}
	}
}
