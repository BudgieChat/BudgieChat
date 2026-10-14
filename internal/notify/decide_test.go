package notify

import (
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	now := time.Now()
	later, earlier := now.Add(time.Hour), now.Add(-time.Hour)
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
		{"dnd started", with(func(j *JobState) { j.DNDUntil = &later }), false, Drop},
		{"dnd ended", with(func(j *JobState) { j.DNDUntil = &earlier }), false, Send},
		{"older than the ttl", with(func(j *JobState) { j.CreatedAt = now.Add(-25 * time.Hour) }), false, Drop},
		{"at the desk, not read", fresh, true, Wait},
		{"away, not read", fresh, false, Send},
	}
	for _, tt := range tests {
		if got := Decide(tt.job, tt.active, now, ttl); got != tt.want {
			t.Errorf("%s: got %d, want %d", tt.name, got, tt.want)
		}
	}
}
