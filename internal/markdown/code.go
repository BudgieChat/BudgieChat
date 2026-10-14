package markdown

import (
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// Token is a piece of a code block. K is one of keyword, string, comment,
// number, type, function, operator, plain; the client theme picks colors.
type Token struct {
	K string `json:"k"`
	V string `json:"v"`
}

// highlight splits code into tokens. An unknown or missing language gives one
// plain token; the language is never guessed.
func highlight(lang, code string) []Token {
	plainCode := []Token{{K: "plain", V: code}}
	if lang == "" {
		return plainCode
	}
	lexer := lexers.Get(lang)
	if lexer == nil {
		return plainCode
	}
	it, err := chroma.Coalesce(lexer).Tokenise(nil, code)
	if err != nil {
		return plainCode
	}
	var out []Token
	for t := it(); t != chroma.EOF; t = it() {
		k := kind(t.Type)
		// neighbours of the same kind are joined to keep the json small
		if n := len(out); n > 0 && out[n-1].K == k {
			out[n-1].V += t.Value
			continue
		}
		out = append(out, Token{K: k, V: t.Value})
	}
	return out
}

func kind(t chroma.TokenType) string {
	switch {
	case t == chroma.KeywordType || t == chroma.NameClass:
		return "type"
	case t.InSubCategory(chroma.NameFunction) || t.InSubCategory(chroma.NameBuiltin):
		return "function"
	case t.InCategory(chroma.Keyword):
		return "keyword"
	case t.InSubCategory(chroma.LiteralString):
		return "string"
	case t.InSubCategory(chroma.LiteralNumber):
		return "number"
	case t.InCategory(chroma.Comment):
		return "comment"
	case t.InCategory(chroma.Operator):
		return "operator"
	}
	return "plain"
}
