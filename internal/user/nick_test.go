package user

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

type nickFixture struct {
	Reserved  []string   `json:"reserved"`
	Valid     []string   `json:"valid"`
	Invalid   []string   `json:"invalid"`
	Normalize [][]string `json:"normalize"`
}

func loadNicks(t *testing.T) nickFixture {
	t.Helper()
	b, err := os.ReadFile("testdata/nicks.json")
	if err != nil {
		t.Fatal(err)
	}
	var f nickFixture
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// the shared fixture and the rules, run through normNick like the handlers do.
func TestNickRules(t *testing.T) {
	f := loadNicks(t)
	if len(f.Valid) < 5 || len(f.Invalid) < 5 {
		t.Fatalf("fixture too small: %d %d", len(f.Valid), len(f.Invalid))
	}
	for _, n := range f.Valid {
		if msg := checkNick(normNick(n)); msg != "" {
			t.Errorf("valid %q: %s", n, msg)
		}
	}
	for _, n := range f.Invalid {
		if msg := checkNick(normNick(n)); msg == "" {
			t.Errorf("invalid %q passed", n)
		}
	}
	for _, n := range f.Reserved {
		if msg := checkNick(n); msg != "this username is reserved" {
			t.Errorf("reserved %q: %q", n, msg)
		}
	}
	if len(f.Reserved) != len(reservedNicks) {
		t.Errorf("fixture has %d reserved nicks, check.go has %d", len(f.Reserved), len(reservedNicks))
	}
	for _, p := range f.Normalize {
		if got := normNick(p[0]); got != p[1] {
			t.Errorf("normNick(%q) = %q, want %q", p[0], got, p[1])
		}
	}
	extra := map[string]string{
		"a": "2 to 15", strings.Repeat("a", 16): "2 to 15", "Channel": "reserved", "HERE": "reserved",
		"ergin.": "end with", "er..gin": "..", ".ergin": "start", "er gin": "only letters", "ERGİN": "only letters",
		"ab\n": "", "a​b": "only letters",
	}
	for n, want := range extra {
		msg := checkNick(normNick(n))
		if want == "" {
			continue
		}
		if !strings.Contains(msg, want) {
			t.Errorf("%q: message %q does not mention %q", n, msg, want)
		}
	}
	// 15 and 16 byte limits: multi byte letters count too (all rejected by charset anyway)
	if checkNick(strings.Repeat("ş", 8)) == "" {
		t.Error("non ascii letters passed")
	}
	if got := normNick("İ"); got != "İ" {
		t.Errorf("non ascii must stay as is, got %q", got)
	}
}

// title is counted in runes and hidden characters are refused.
func TestTitleRules(t *testing.T) {
	ok := []string{"", "CEO 👨‍💻", strings.Repeat("a", 60), strings.Repeat("👩‍👩‍👧", 12), "🇹🇷 Istanbul", "مدير"}
	bad := []string{strings.Repeat("a", 61), strings.Repeat("👩‍👩‍👧", 13), "a\nb", "a\tb", "a​b", "a‮b", "a\x00b", strings.Repeat("ç", 61)}
	for _, s := range ok {
		if msg := checkTitle(s); msg != "" {
			t.Errorf("%q: %s", s, msg)
		}
	}
	for _, s := range bad {
		if checkTitle(s) == "" {
			t.Errorf("%q passed", s)
		}
	}
}

// PROTOCOL.md names every reserved nick in its nick rules.
func TestReservedNicksDocumented(t *testing.T) {
	b, err := os.ReadFile("../../PROTOCOL.md")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("PROTOCOL.md is not in this checkout")
	}
	if err != nil {
		t.Fatal(err)
	}
	var rule string
	for line := range strings.Lines(string(b)) {
		if strings.HasPrefix(line, "`nick` is the handle") {
			rule = line
		}
	}
	for n := range reservedNicks {
		if !strings.Contains(rule, "`"+n+"`") {
			t.Errorf("PROTOCOL.md does not list %q as reserved", n)
		}
	}
}
