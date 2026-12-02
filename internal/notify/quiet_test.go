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
		rule  Rule
		want  Quiet
		until time.Time
	}{
		{"no dnd", nil, quiet, Loud, time.Time{}},
		{"ended", &model.DND{Since: ago, Until: &ago}, nil, Loud, time.Time{}},
		{"ends right now", &model.DND{Since: ago, Until: &now}, nil, Loud, time.Time{}},
		{"plain, until later", &model.DND{Since: ago, Until: &later}, nil, Mute, time.Time{}},
		{"plain, until turned off", &model.DND{Since: ago}, nil, Mute, time.Time{}},
		{"a mode with no rule is plain", &model.DND{Since: ago, Mode: "focus"}, nil, Mute, time.Time{}},
		{"mode, quiet phase", &model.DND{Since: ago, Until: &later, Mode: "focus"}, quiet, Hush, breakAt},
		{"mode, ends before the break", &model.DND{Since: ago, Until: &soon, Mode: "focus"}, quiet, Hush, soon},
		{"mode, a break", &model.DND{Since: ago, Mode: "focus"}, open, Loud, time.Time{}},
	}
	for _, tt := range tests {
		got, until := QuietAt(tt.dnd, now, tt.rule)
		if got != tt.want || !until.Equal(tt.until) {
			t.Errorf("%s: got %d %v, want %d %v", tt.name, got, until, tt.want, tt.until)
		}
	}
}
