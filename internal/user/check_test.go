package user

import (
	"strings"
	"testing"
	"time"
)

func TestChecks(t *testing.T) {
	tests := []struct {
		name string
		msg  string
		ok   bool
	}{
		{"email", checkEmail("ada@example.com"), true},
		{"email with name", checkEmail("Ada <ada@example.com>"), false},
		{"email without at", checkEmail("ada"), false},
		{"email too long", checkEmail(strings.Repeat("a", 250) + "@b.co"), false},
		{"password", checkPassword("12345678"), true},
		{"short password", checkPassword("1234567"), false},
		{"long password", checkPassword(strings.Repeat("a", 73)), false},
		{"name", checkName("Ada"), true},
		{"empty name", checkName(""), false},
		{"80 runes", checkName(strings.Repeat("ç", 80)), true},
		{"81 runes", checkName(strings.Repeat("ç", 81)), false},
		{"device", device{"ios", "phone"}.check(), true},
		{"bad platform", device{"tv", ""}.check(), false},
		{"long device name", device{"web", strings.Repeat("a", 101)}.check(), false},
	}
	for _, tt := range tests {
		if (tt.msg == "") != tt.ok {
			t.Errorf("%s: got %q", tt.name, tt.msg)
		}
	}
	if got := firstProblem("", "b", "c"); got != "b" {
		t.Errorf("firstProblem = %q", got)
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter()
	now := time.Now()
	for range 3 {
		l.fail("k", now)
	}
	if !l.blocked("k", 3, now) || l.blocked("k", 4, now) || l.blocked("other", 3, now) {
		t.Fatal("wrong count")
	}
	// the window ends after 15 minutes
	later := now.Add(limitWindow)
	if l.blocked("k", 3, later) {
		t.Fatal("still blocked after the window")
	}
	// a fail in a new window starts from one, and old keys are swept
	l.fail("new", later.Add(time.Second))
	if _, ok := l.fails["k"]; ok {
		t.Fatal("old key not swept")
	}
	l.fail("k", later)
	if l.blocked("k", 2, later) {
		t.Fatal("count did not restart")
	}
	l.reset("k")
	if _, ok := l.fails["k"]; ok {
		t.Fatal("reset did not clear the key")
	}
}
