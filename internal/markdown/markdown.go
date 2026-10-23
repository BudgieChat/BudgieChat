// Package markdown reads a message body the way clients draw it, for mentions
// and push text. Clients parse and draw the body themselves. Only a Slack like
// subset is parsed: bold, italic, strike, inline code, fenced code, quote, lists
// and links. Everything else stays plain text.
package markdown

import (
	"bytes"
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
// Inline types: text, b, i, s, code, br, mention. Links keep only their text.
type Node struct {
	T string
	V string // text, code, mention ("123", "channel" or "here")
	C []Node
}

var md = goldmark.New(
	goldmark.WithParser(parser.NewParser(
		// no headings, thematic breaks or html. Indented lines are read as code
		// only to keep them: clients show them as text, and so does the walker.
		parser.WithBlockParsers(
			util.Prioritized(parser.NewListParser(), 300),
			util.Prioritized(parser.NewListItemParser(), 400),
			util.Prioritized(parser.NewCodeBlockParser(), 600),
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
		parser.WithParagraphTransformers(append(parser.DefaultParagraphTransformers(),
			util.Prioritized(tooManyMarks{}, 1000))...),
	)),
	goldmark.WithExtensions(extension.Strikethrough, extension.Linkify),
)

// Parse returns the tree of a body. It never fails; odd input becomes text.
func Parse(body string) []Node {
	w := walker{src: []byte(body)}
	return w.blocks(md.Parser().Parse(text.NewReader(w.src)))
}

// walker turns goldmark's ast of one body into Nodes.
type walker struct {
	src []byte
}

func (w walker) blocks(parent ast.Node) []Node {
	out := []Node{}
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		switch n := n.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			out = append(out, Node{T: "p", C: w.inlines(n)})
		case *asWritten, *ast.CodeBlock:
			out = append(out, Node{T: "p", C: w.lines(n)})
		case *ast.FencedCodeBlock:
			var code bytes.Buffer
			for i := 0; i < n.Lines().Len(); i++ {
				seg := n.Lines().At(i)
				code.Write(seg.Value(w.src))
			}
			out = append(out, Node{T: "pre", V: code.String()})
		case *ast.Blockquote:
			out = append(out, Node{T: "quote", C: w.blocks(n)})
		case *ast.List:
			t := "ul"
			if n.IsOrdered() {
				t = "ol"
			}
			out = append(out, Node{T: t, C: w.blocks(n)})
		case *ast.ListItem:
			out = append(out, Node{T: "li", C: w.blocks(n)})
		default:
			out = append(out, w.blocks(n)...)
		}
	}
	return out
}

// inlines converts the children of a block. Text pieces next to each other are
// joined first: goldmark can split "<@12>" in two at the "<".
func (w walker) inlines(parent ast.Node) []Node {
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
			buf.Write(util.UnescapePunctuations(n.Value(w.src))) // \* is a plain *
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
			out = append(out, Node{T: t, C: w.inlines(n)})
		case *extast.Strikethrough:
			out = append(out, Node{T: "s", C: w.inlines(n)})
		case *ast.CodeSpan:
			var code strings.Builder
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					code.Write(t.Value(w.src))
				}
			}
			out = append(out, Node{T: "code", V: code.String()})
		case *ast.AutoLink:
			out = append(out, Node{T: "text", V: string(n.Label(w.src))})
		default: // links and images keep their text
			out = append(out, w.inlines(n)...)
		}
	}
	flush()
	return out
}

// lines is the text of a block that is not parsed, a line each, with mentions.
func (w walker) lines(n ast.Node) []Node {
	out := []Node{}
	for i := 0; i < n.Lines().Len(); i++ {
		if i > 0 {
			out = append(out, Node{T: "br"})
		}
		seg := n.Lines().At(i)
		out = append(out, splitMentions(strings.TrimRight(string(seg.Value(w.src)), "\n"))...)
	}
	return out
}

// maxMarks is how many *, _ and ~ a paragraph may have and still be parsed.
// Emphasis takes time quadratic in them: a message of nothing else could hold
// the server, and every client that draws it. web/src/lib/markdown.ts has the
// same limit and shows such a paragraph as written, mentions included.
const maxMarks = 300

// asWritten is a paragraph with more marks than that, kept as written.
type asWritten struct{ ast.BaseBlock }

var kindAsWritten = ast.NewNodeKind("AsWritten")

func (n *asWritten) Kind() ast.NodeKind { return kindAsWritten }
func (n *asWritten) IsRaw() bool        { return true }
func (n *asWritten) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, nil, nil)
}

type tooManyMarks struct{}

func (tooManyMarks) Transform(p *ast.Paragraph, r text.Reader, _ parser.Context) {
	marks := 0
	for i := 0; i < p.Lines().Len(); i++ {
		seg := p.Lines().At(i)
		for _, c := range seg.Value(r.Source()) {
			if c == '*' || c == '_' || c == '~' {
				marks++
			}
		}
	}
	if marks <= maxMarks || p.Parent() == nil {
		return
	}
	n := &asWritten{}
	n.SetLines(p.Lines())
	p.Parent().ReplaceChild(p.Parent(), p, n)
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
