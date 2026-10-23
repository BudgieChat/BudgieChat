package markdown

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// testdata/cases.json is shared with the web client: it checks the tree, this
// checks that the server finds the same mentions as the client draws.
func TestCases(t *testing.T) {
	b, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		In       string `json:"in"`
		Mentions struct {
			Users   []string `json:"users"`
			Channel bool     `json:"channel"`
			Here    bool     `json:"here"`
		} `json:"mentions"`
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		users, channel, here := Mentions(Parse(c.In))
		got := []string{}
		for _, id := range users {
			got = append(got, strconv.FormatInt(id, 10))
		}
		if !slices.Equal(got, c.Mentions.Users) || channel != c.Mentions.Channel || here != c.Mentions.Here {
			t.Errorf("%q: got %v %v %v, want %+v", c.In, got, channel, here, c.Mentions)
		}
	}
}

func TestDeep(t *testing.T) {
	for _, in := range []string{
		strings.Repeat(">", 5000) + " deep *x*",
		strings.Repeat("- ", 200) + "deep *x*",
		strings.Repeat("*a _", 200) + "deep x" + strings.Repeat("_ a*", 200),
		strings.Repeat("![", 200) + "deep x" + strings.Repeat("](https://a.b)", 200),
	} {
		if !strings.Contains(PlainText(Parse(in), nil), "deep") {
			t.Errorf("%.10q...: text is lost", in)
		}
	}
}

func TestPlainText(t *testing.T) {
	got := PlainText(Parse("hi <@8>, see **this** and <!here>\nnext line\n\n- a\n- b\n\n```go\nx := 1\n```\n[link](https://a.b) <https://c.d>"), map[string]string{"8": "Bob"})
	want := "hi @Bob, see this and @here\nnext line\na\nb\nx := 1\nlink https://c.d"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if got := PlainText(Parse("<@99>"), nil); got != "@99" {
		t.Fatalf("unknown user: %q", got)
	}
}
