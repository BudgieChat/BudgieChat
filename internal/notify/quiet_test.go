package notify

import (
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/model"
)

func TestQuietAt(t *testing.T) {
	now := time.Now()
	ago, soon, later := now.Add(-time.Minute), now.Add(time.Minute), now.Add(time.Hour)
	breakAt := now.Add(10 * time.Minute)
	quiet := func(since, now time.Time) (bool, time.Time) { return true, breakAt }
	open := func(since, now time.Time) (bool, time.Time) { return false, later }

	tests := []struct {
		name  string
		dnd   *model.DND
		focus Focus
		want  Quiet
		until time.Time
	}{
		{"no dnd", nil, quiet, Loud, time.Time{}},
		{"ended", &model.DND{Since: ago, Until: &ago}, nil, Loud, time.Time{}},
		{"ends right now", &model.DND{Since: ago, Until: &now}, nil, Loud, time.Time{}},
		{"plain, until later", &model.DND{Since: ago, Until: &later}, quiet, Mute, time.Time{}},
		{"plain, until turned off", &model.DND{Since: ago}, nil, Mute, time.Time{}},
		{"focus without pro is plain", &model.DND{Since: ago, Focus: true}, nil, Mute, time.Time{}},
		{"focus, quiet phase", &model.DND{Since: ago, Until: &later, Focus: true}, quiet, Hush, breakAt},
		{"focus, ends before the break", &model.DND{Since: ago, Until: &soon, Focus: true}, quiet, Hush, soon},
		{"focus, a break", &model.DND{Since: ago, Focus: true}, open, Loud, time.Time{}},
	}
	for _, tt := range tests {
		got, until := QuietAt(tt.dnd, now, tt.focus)
		if got != tt.want || !until.Equal(tt.until) {
			t.Errorf("%s: got %d %v, want %d %v", tt.name, got, until, tt.want, tt.until)
		}
	}
}
