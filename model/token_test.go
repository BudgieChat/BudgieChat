package model

import (
	"strings"
	"testing"
)

// what a token of each platform may hold.
func TestTokenValid(t *testing.T) {
	for _, tt := range []struct {
		platform, value string
		want            bool
	}{
		{"ios", "0123456789abcdefABCDEF", true},
		{"ios", strings.Repeat("a", 4096), true},
		{"ios", strings.Repeat("a", 4097), false},
		{"ios", "", false},
		{"ios", "g", false},
		{"ios", "ab-cd", false},
		{"ios", "ab_cd", false},
		{"ios", "ab:cd", false},
		{"ios", "ab cd", false},
		{"ios", "ab\n", false},
		{"ios", "İ", false},
		{"ios", "ı", false},
		{"ios", "😀", false},
		{"ios", "ab\x00", false},
		{"ios", "ab\xff", false},
		{"android", "cX9-_:APA91bH0-ab_Zz", true},
		{"android", "abcdef", true},
		{"android", strings.Repeat("Z", 4096), true},
		{"android", strings.Repeat("Z", 4097), false},
		{"android", "", false},
		{"android", "a b", false},
		{"android", "a+b", false},
		{"android", "a/b", false},
		{"android", "a=b", false},
		{"android", "a.b", false},
		{"android", "İ", false},
		{"android", "ab\xff", false},
		{"", "ab", false},
		{"web", "ab", false},
		{"macos", "ab", false},
		{"IOS", "ab", false},
	} {
		if got := (Token{Platform: tt.platform, Value: tt.value}).Valid(); got != tt.want {
			t.Errorf("%s %.20q: %v, want %v", tt.platform, tt.value, got, tt.want)
		}
	}
}
