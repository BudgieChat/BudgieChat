package channel

import (
	"slices"
	"testing"
)

func TestDMKey(t *testing.T) {
	tests := []struct {
		me     int64
		others []int64
		max    int
		key    string
		ids    []int64
	}{
		{5, []int64{3}, 9, "3:5", []int64{3, 5}},
		{5, []int64{15, 3, 8}, 9, "3:5:8:15", []int64{3, 5, 8, 15}},
		{5, []int64{3, 3, 5}, 9, "3:5", []int64{3, 5}}, // repeats and me are dropped
		{5, []int64{5}, 9, "5", []int64{5}},            // dm with yourself
		{5, []int64{1, 2}, 3, "1:2:5", []int64{1, 2, 5}},
		{5, []int64{1, 2, 3}, 3, "", nil}, // four people with me
	}
	for _, tt := range tests {
		key, ids, err := dmKey(tt.me, tt.others, tt.max)
		if tt.key == "" {
			if err == nil {
				t.Errorf("%v: want error, got %q", tt.others, key)
			}
			continue
		}
		if err != nil || key != tt.key || !slices.Equal(ids, tt.ids) {
			t.Errorf("%v: got %q %v %v", tt.others, key, ids, err)
		}
	}
}
