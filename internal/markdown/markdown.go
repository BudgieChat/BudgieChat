// Package markdown turns a message body into the JSON tree clients draw.
// Only a Slack like subset is parsed: bold, italic, strike, inline code,
// fenced code, quote, lists and links. Everything else stays plain text.
package markdown

import (
	"bytes"
	"net/url"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Node is one element of the tree. Block types: p, pre, quote, ul, ol, li.
// Inline types: text, b, i, s, code, a, br, mention.
type Node struct {
	T      string  `json:"t"`
	V      string  `json:"v,omitempty"` // text, inline code, mention ("123", "channel" or "here")
	C      []Node  `json:"c,omitempty"`
	Href   string  `json:"href,omitempty"`
	Lang   string  `json:"lang,omitempty"`  // pre
	Start  int     `json:"start,omitempty"` // ol
	Tokens []Token `json:"tokens,omitempty"`
}

var md = goldmark.New(
	goldmark.WithParser(parser.NewParser(
		// no headings, thematic breaks, indented code or html
		parser.WithBlockParsers(
			util.Prioritized(parser.NewListParser(), 300),
			util.Prioritized(parser.NewListItemParser(), 400),
			util.Prioritized(parser.NewFencedCodeBlockParser(), 700),
			util.Prioritized(parser.NewBlockquoteParser(), 800),
			util.Prioritized(parser.NewParagraphParser(), 1000),
		),
		// no raw html, so <!here> stays text
		parser.WithInlineParsers(
			util.Prioritized(parser.NewCodeSpanParser(), 100),
			util.Prioritized(parser.NewLinkParser(), 200),
			util.Prioritized(parser.NewAutoLinkParser(), 300),
			util.Prioritized(parser.NewEmphasisParser(), 500),
		),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
	)),
	goldmark.WithExtensions(extension.Strikethrough, extension.Linkify),
)

// Parse returns the tree of a body. It never fails; odd input becomes text.
func Parse(body string) []Node {
	src := []byte(body)
	doc := md.Parser().Parse(text.NewReader(src))
	return blocks(doc, src)
}

func blocks(parent ast.Node, src []byte) []Node {
	out := []Node{}
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		switch n := n.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			out = append(out, Node{T: "p", C: inlines(n, src)})
		case *ast.FencedCodeBlock:
			var code bytes.Buffer
			for i := 0; i < n.Lines().Len(); i++ {
				seg := n.Lines().At(i)
				code.Write(seg.Value(src))
			}
			lang := string(n.Language(src))
			out = append(out, Node{T: "pre", Lang: lang, Tokens: highlight(lang, code.String())})
		case *ast.Blockquote:
			out = append(out, Node{T: "quote", C: blocks(n, src)})
		case *ast.List:
			l := Node{T: "ul", C: blocks(n, src)}
			if n.IsOrdered() {
				l.T, l.Start = "ol", n.Start
			}
			out = append(out, l)
		case *ast.ListItem:
			out = append(out, Node{T: "li", C: blocks(n, src)})
		default:
			out = append(out, blocks(n, src)...)
		}
	}
	return out
}

// inlines converts the children of a block. Text pieces next to each other are
// joined first: goldmark can split "<@12>" in two at the "<".
func inlines(parent ast.Node, src []byte) []Node {
	out := []Node{}
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			out = append(out, splitMentions(buf.String())...)
			buf.Reset()
		}
	}
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		switch n := n.(type) {
		case *ast.Text:
			buf.Write(util.UnescapePunctuations(n.Value(src))) // \* is a plain *
			if n.SoftLineBreak() || n.HardLineBreak() {
				flush()
				out = append(out, Node{T: "br"})
			}
			continue
		case *ast.String:
			buf.Write(n.Value)
			continue
		}
		flush()
		switch n := n.(type) {
		case *ast.Emphasis:
			t := "i"
			if n.Level == 2 {
				t = "b"
			}
			out = append(out, Node{T: t, C: inlines(n, src)})
		case *extast.Strikethrough:
			out = append(out, Node{T: "s", C: inlines(n, src)})
		case *ast.CodeSpan:
			var code strings.Builder
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					code.Write(t.Value(src))
				}
			}
			out = append(out, Node{T: "code", V: code.String()})
		case *ast.Link:
			out = append(out, link(string(n.Destination), inlines(n, src)))
		case *ast.Image: // no inline images; show it as a link
			out = append(out, link(string(n.Destination), inlines(n, src)))
		case *ast.AutoLink:
			href := string(n.URL(src))
			if n.AutoLinkType == ast.AutoLinkEmail {
				href = "mailto:" + href
			}
			out = append(out, link(href, []Node{{T: "text", V: string(n.Label(src))}}))
		default:
			out = append(out, inlines(n, src)...)
		}
	}
	flush()
	return out
}

// link drops links with a scheme other than http, https or mailto, like javascript:.
func link(href string, children []Node) Node {
	u, err := url.Parse(href)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "mailto") {
		return Node{T: "text", V: plain(children)}
	}
	return Node{T: "a", Href: href, C: children}
}

// plain is the text of nodes without any marks.
func plain(nodes []Node) string {
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(n.V)
		b.WriteString(plain(n.C))
	}
	return b.String()
}

// PlainText is the text of a tree without marks, for push notifications.
// names maps user ids to display names; blocks end with a new line.
func PlainText(nodes []Node, names map[string]string) string {
	var b strings.Builder
	var walk func([]Node)
	walk = func(nodes []Node) {
		for _, n := range nodes {
			switch n.T {
			case "mention":
				if name, ok := names[n.V]; ok {
					b.WriteString("@" + name)
				} else {
					b.WriteString("@" + n.V)
				}
			case "br":
				b.WriteString("\n")
			case "pre":
				for _, t := range n.Tokens {
					b.WriteString(t.V)
				}
			default:
				b.WriteString(n.V)
				walk(n.C)
			}
			if (n.T == "p" || n.T == "pre" || n.T == "li") && !strings.HasSuffix(b.String(), "\n") {
				b.WriteString("\n")
			}
		}
	}
	walk(nodes)
	return strings.TrimSpace(b.String())
}
