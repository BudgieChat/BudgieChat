package main

import (
	"maps"
	"testing"
)

func TestParseKeys(t *testing.T) {
	got, err := parseKeys("a=100, b=0")
	if err != nil || !maps.Equal(got, map[string]int{"a": 100, "b": 0}) {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"", "a", "a=x", "=5", "a=-1", "a=1,"} {
		if _, err := parseKeys(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}
