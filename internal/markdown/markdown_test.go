package markdown

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", `[]`},
		{"hello *world* and **bold** ~~gone~~",
			`[{"t":"p","c":[{"t":"text","v":"hello "},{"t":"i","c":[{"t":"text","v":"world"}]},{"t":"text","v":" and "},{"t":"b","c":[{"t":"text","v":"bold"}]},{"t":"text","v":" "},{"t":"s","c":[{"t":"text","v":"gone"}]}]}]`},
		{"hi <@12> and <!here>\n<!channel> at start",
			`[{"t":"p","c":[{"t":"text","v":"hi "},{"t":"mention","v":"12"},{"t":"text","v":" and "},{"t":"mention","v":"here"},{"t":"br"},{"t":"mention","v":"channel"},{"t":"text","v":" at start"}]}]`},
		// headings, rules, indented code and html are not in the subset
		{"# not a heading\n---\n    indented",
			`[{"t":"p","c":[{"t":"text","v":"# not a heading"},{"t":"br"},{"t":"text","v":"---"},{"t":"br"},{"t":"text","v":"indented"}]}]`},
		{"<b>html</b>", `[{"t":"p","c":[{"t":"text","v":"<b>html</b>"}]}]`},
		{"> quote\n\n- a\n\n3. c",
			`[{"t":"quote","c":[{"t":"p","c":[{"t":"text","v":"quote"}]}]},{"t":"ul","c":[{"t":"li","c":[{"t":"p","c":[{"t":"text","v":"a"}]}]}]},{"t":"ol","c":[{"t":"li","c":[{"t":"p","c":[{"t":"text","v":"c"}]}]}],"start":3}]`},
		{"see www.example.org, <a@b.co>",
			`[{"t":"p","c":[{"t":"text","v":"see "},{"t":"a","c":[{"t":"text","v":"www.example.org"}],"href":"http://www.example.org"},{"t":"text","v":", "},{"t":"a","c":[{"t":"text","v":"a@b.co"}],"href":"mailto:a@b.co"}]}]`},
		// only http, https and mailto links; images become links
		{"[x](javascript:alert(1)) ![img](https://i.png)",
			`[{"t":"p","c":[{"t":"text","v":"x"},{"t":"text","v":" "},{"t":"a","c":[{"t":"text","v":"img"}],"href":"https://i.png"}]}]`},
		{"`code <@1>` \\*not em\\*",
			`[{"t":"p","c":[{"t":"code","v":"code <@1>"},{"t":"text","v":" *not em*"}]}]`},
		{"```nosuchlang\nx\n```", `[{"t":"pre","lang":"nosuchlang","tokens":[{"k":"plain","v":"x\n"}]}]`},
		{"```\nplain <@5>\n```", `[{"t":"pre","tokens":[{"k":"plain","v":"plain <@5>\n"}]}]`},
	}
	for _, tt := range tests {
		// json.Marshal writes < as \u003c; this keeps the cases readable
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.Encode(Parse(tt.in))
		if got := strings.TrimSpace(b.String()); got != tt.want {
			t.Errorf("%q\n got %s\nwant %s", tt.in, got, tt.want)
		}
	}
}

func TestHighlight(t *testing.T) {
	got := highlight("go", "func main() { x := 1 // hi\n}")
	kinds := map[string]string{}
	for _, tok := range got {
		kinds[strings.TrimSpace(tok.V)] = tok.K
	}
	for v, k := range map[string]string{"func": "keyword", "main": "function", ":=": "operator", "1": "number", "// hi": "comment"} {
		if kinds[v] != k {
			t.Errorf("%q is %q, want %q (%v)", v, kinds[v], k, got)
		}
	}
	var all strings.Builder
	for i, tok := range got {
		all.WriteString(tok.V)
		if i > 0 && got[i-1].K == tok.K {
			t.Errorf("tokens %d and %d have the same kind", i-1, i)
		}
	}
	if all.String() != "func main() { x := 1 // hi\n}" {
		t.Errorf("tokens lost text: %q", all.String())
	}
	for _, tt := range []struct{ code, kind string }{
		{`"s"`, "string"}, {"var x int", "type"},
	} {
		if !slices.ContainsFunc(highlight("go", tt.code), func(tok Token) bool { return tok.K == tt.kind }) {
			t.Errorf("%q has no %s token", tt.code, tt.kind)
		}
	}
}

func TestMentions(t *testing.T) {
	users, channel, here := Mentions(Parse("<@3> hi <@15>\n> <!here> and <@3>\n```\n<@99> <!channel>\n```\n`<@98>`"))
	// code is not searched; repeats are fine, the store dedupes by primary key
	if !slices.Equal(users, []int64{3, 15, 3}) || channel || !here {
		t.Fatalf("got %v %v %v", users, channel, here)
	}
	if _, channel, _ := Mentions(Parse("- <!channel>")); !channel {
		t.Fatal("channel mention in a list")
	}
}

func TestCache(t *testing.T) {
	c := NewCache()
	first := c.Render(1, nil, "*a*", 1000)
	if string(first) != `[{"t":"p","c":[{"t":"i","c":[{"t":"text","v":"a"}]}]}]` {
		t.Fatalf("render: %s", first)
	}
	// the key is (id, edited_at), so the body is not read again
	if got := c.Render(1, nil, "changed", 1000); string(got) != string(first) {
		t.Fatalf("cache miss: %s", got)
	}
	edited := time.Now()
	if got := c.Render(1, &edited, "changed", 1000); !strings.Contains(string(got), "changed") {
		t.Fatalf("edited message: %s", got)
	}

	// over the limit the least recently used goes first
	c = NewCache()
	size := len(c.Render(1, nil, "one", 1000))
	c.Render(2, nil, "two", 1000)
	c.Render(1, nil, "one", 1000) // 1 is now newer than 2
	c.Render(3, nil, "333", 2*size)
	if _, ok := c.items[cacheKey{id: 2}]; ok || len(c.items) != 2 || c.size != 2*size {
		t.Fatalf("items %v, size %d", c.items, c.size)
	}
}

func TestPlainText(t *testing.T) {
	got := PlainText(Parse("hi <@8>, see **this** and <!here>\nnext line\n\n- a\n- b\n\n```go\nx := 1\n```"), map[string]string{"8": "Bob"})
	want := "hi @Bob, see this and @here\nnext line\na\nb\nx := 1"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if got := PlainText(Parse("<@99>"), nil); got != "@99" {
		t.Fatalf("unknown user: %q", got)
	}
}
