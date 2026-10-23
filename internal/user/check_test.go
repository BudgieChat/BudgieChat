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
	now := time.Now()
	// tries a key gets before it is stopped
	tries := func(l *limiter, key string, max int, at time.Time) int {
		n := 0
		for range 10 {
			if l.take(key, max, at) {
				n++
			}
		}
		return n
	}

	// take counts before the check: a burst gets max tries, not more
	l := newLimiter(1 << 10)
	if n := tries(l, "k", 3, now); n != 3 {
		t.Fatalf("a burst got %d tries", n)
	}
	// a right one gives back only its own; a reset clears the key
	l.refund("k", now)
	if n := tries(l, "k", 3, now); n != 1 {
		t.Fatalf("after a refund: %d tries", n)
	}
	l.reset("k")
	if n := tries(l, "k", 3, now); n != 3 {
		t.Fatalf("after a reset: %d tries", n)
	}
	// the window ends after 15 minutes
	if n := tries(l, "k", 3, now.Add(limitWindow)); n != 3 {
		t.Fatalf("a new window: %d tries", n)
	}

	// one bucket: every key shares it. Both count toward the limit, and a reset
	// or refund of one never lowers the other's count
	one := newLimiter(1)
	one.take("victim", 10, now)
	one.take("victim", 10, now)
	one.take("other", 10, now)
	one.take("other", 10, now)
	one.reset("other")
	if n := tries(one, "victim", 4, now); n != 0 {
		t.Fatalf("a reset of another key cleared the victim's count: %d", n)
	}
	one.reset("victim")
	if n := tries(one, "victim", 3, now); n != 1 {
		t.Fatalf("the owner's reset must leave the other key's tries: %d", n)
	}
	if len(l.fails) != 1<<10 {
		t.Fatal("the memory must stay fixed")
	}
}
