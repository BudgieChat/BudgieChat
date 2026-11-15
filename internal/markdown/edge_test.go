package markdown

import (
	"strings"
	"testing"
	"time"
)

func isPlainText(t *testing.T, in string) bool {
	t.Helper()
	nodes := Parse(in)
	if len(nodes) == 0 {
		t.Fatalf("no nodes for %.20q", in)
	}
	for _, n := range nodes {
		for _, c := range n.C {
			switch c.T {
			case "b", "i", "s", "code", "link":
				return false
			}
		}
	}
	return true
}

// the long run rule, at its edge, in the units the clients use.
func TestLongRun(t *testing.T) {
	for _, tt := range []struct {
		name  string
		in    string
		plain bool
	}{
		{"1999 chars", "**b** " + strings.Repeat("!", 1999), false},
		{"2000 chars", "**b** " + strings.Repeat("!", 2000), true},
		{"2001 chars", "**b** " + strings.Repeat("!", 2001), true},
		{"run split by a space", "**b** " + strings.Repeat("!", 1500) + " " + strings.Repeat("!", 1500), false},
		{"run split by a tab", "**b** " + strings.Repeat("!", 1500) + "\t" + strings.Repeat("!", 1500), false},
		{"run split by a line break", "**b** " + strings.Repeat("!", 1500) + "\n" + strings.Repeat("!", 1500), false},
		{"run split by CRLF", "**b** " + strings.Repeat("!", 1500) + "\r\n" + strings.Repeat("!", 1500), false},
		{"2000 after a line break", "**b**\n" + strings.Repeat("!", 2000), true},
		{"runes not bytes: 1999 two byte runes", "**b** " + strings.Repeat("é", 1999), false},
		{"runes not bytes: 2000 two byte runes", "**b** " + strings.Repeat("é", 2000), true},
		{"runes not bytes: 1999 emoji", "**b** " + strings.Repeat("😀", 1999), false},
		{"turkish letters 2000", "**b** " + strings.Repeat("İı", 1000), true},
		{"turkish letters 1998", "**b** " + strings.Repeat("İı", 999), false},
		{"nbsp is not a separator", "**b** " + strings.Repeat("! ", 1100), true},
		{"a long run in a quote", "> **b** " + strings.Repeat("!", 2000), true},
		{"a long run in a list item", "- **b** " + strings.Repeat("!", 2000), true},
		{"normal text", "**b** hello", false},
	} {
		if got := isPlainText(t, tt.in); got != tt.plain {
			t.Errorf("%s: plain=%v, want %v", tt.name, got, tt.plain)
		}
	}
	// mentions in a paragraph that fell back to text still count
	in := "**b** " + strings.Repeat("!", 2000) + " <@5> <!here>"
	users, ch, here := Mentions(Parse(in))
	if len(users) != 1 || users[0] != 5 || ch || !here {
		t.Errorf("mentions: %v %v %v", users, ch, here)
	}
}

// the mention scan is linear and independent of the parser.
func TestUserMentions(t *testing.T) {
	got := UserMentions("hi <@1> and <@22>, again <@1> <!here> <@x> <@> <@ 5> <@99999999999999999999> <@0007>")
	want := []int64{1, 22, 1, 7}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if len(UserMentions("")) != 0 || len(UserMentions("hello")) != 0 {
		t.Fatal("empty")
	}
	// code spans are found as well; fine for names
	if got := UserMentions("`<@5>`"); len(got) != 1 {
		t.Fatalf("code span: %v", got)
	}
	for _, in := range []string{strings.Repeat("[a](", 5000), strings.Repeat("<@", 10000), strings.Repeat("<@1", 10000), strings.Repeat("!", 100000) + "<@3>", strings.Repeat("a@a", 30000)} {
		start := time.Now()
		UserMentions(in)
		if d := time.Since(start); d > 200*time.Millisecond {
			t.Errorf("%.12q: %v", in, d)
		}
	}
	// the parser path was the slow one: the same inputs should still not hang Parse past the guard
	start := time.Now()
	Parse("**b** " + strings.Repeat("!", 20000) + " <@5>")
	Parse(strings.Repeat("!", 20000))
	Parse(strings.Repeat("a", 19998) + "@a")
	if d := time.Since(start); d > time.Second {
		t.Errorf("parse of long runs: %v", d)
	}
}
