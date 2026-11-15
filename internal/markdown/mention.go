package markdown

import (
	"regexp"
	"strconv"
)

// Mentions are stored in the body as <@123>, <!channel> and <!here>,
// so a changed name does not break old messages.
var mentionRe = regexp.MustCompile(`<@(\d+)>|<!(channel|here)>`)

func splitMentions(s string) []Node {
	var out []Node
	last := 0
	for _, m := range mentionRe.FindAllStringSubmatchIndex(s, -1) {
		if m[0] > last {
			out = append(out, Node{T: "text", V: s[last:m[0]]})
		}
		var v string
		if m[2] >= 0 {
			v = s[m[2]:m[3]] // user id
		} else {
			v = s[m[4]:m[5]] // channel or here
		}
		out = append(out, Node{T: "mention", V: v})
		last = m[1]
	}
	if last < len(s) {
		out = append(out, Node{T: "text", V: s[last:]})
	}
	return out
}

// Mentions lists who the tree mentions. Code is never searched: it has no mention nodes.
func Mentions(nodes []Node) (users []int64, channel, here bool) {
	var walk func([]Node)
	walk = func(nodes []Node) {
		for _, n := range nodes {
			if n.T == "mention" {
				switch n.V {
				case "channel":
					channel = true
				case "here":
					here = true
				default:
					if id, err := strconv.ParseInt(n.V, 10, 64); err == nil {
						users = append(users, id)
					}
				}
			}
			walk(n.C)
		}
	}
	walk(nodes)
	return users, channel, here
}

// UserMentions lists the <@id>s of a body in one pass, without the parser:
// for names next to a message, where a few extra (from code) do no harm.
func UserMentions(body string) []int64 {
	var users []int64
	for _, m := range mentionRe.FindAllStringSubmatch(body, -1) {
		if id, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			users = append(users, id)
		}
	}
	return users
}
