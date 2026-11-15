package user

import (
	"net/mail"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/httpx"
)

// Each check returns a message for the client, or "" when the value is fine.

func checkEmail(e string) string {
	a, err := mail.ParseAddress(e)
	if err != nil || a.Address != e || len(e) > 254 {
		return "email is not valid"
	}
	return ""
}

func checkName(n string) string {
	if httpx.Blank(n) || utf8.RuneCountInString(n) > 80 {
		return "name must be 1 to 80 characters"
	}
	if strings.ContainsFunc(n, httpx.Hidden) {
		return "name has characters that cannot be seen"
	}
	return ""
}

// normNick trims and folds ASCII case only, the same fold the store's lower() uses.
func normNick(n string) string { return asciiLower(strings.TrimSpace(n)) }

// reservedNicks are broadcast mentions and names people could mistake for staff or
// the system. testdata/nicks.json lists the same ones for the client tests.
var reservedNicks = map[string]bool{
	"channel": true, "here": true, "everyone": true, "all": true, "team": true, "ai": true,
	"assistant": true, "bot": true, "system": true, "help": true, "info": true,
	"budgie": true, "admin": true, "administrator": true, "owner": true, "mod": true,
	"moderator": true, "staff": true, "support": true, "security": true, "official": true,
	"unknown": true, "deleted": true, "noreply": true, "me": true, "you": true,
}

// checkNick wants a normNick'd value. The end rule keeps "@ergin." at the end
// of a sentence a mention of ergin.
func checkNick(n string) string {
	switch {
	case len(n) < 2 || len(n) > 15:
		return "username must be 2 to 15 characters"
	case strings.ContainsFunc(n, func(c rune) bool { return !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '.' || c == '_') }):
		return "username can have only letters a-z, numbers, . and _"
	case n[0] == '.' || n[0] == '_':
		return "username must start with a letter or number"
	case strings.HasSuffix(n, "."):
		return "username cannot end with ."
	case strings.Contains(n, ".."):
		return "username cannot have .. in it"
	case reservedNicks[n]:
		return "this username is reserved"
	}
	return ""
}

// checkTitle wants a trimmed value; "" is no title.
func checkTitle(t string) string {
	if utf8.RuneCountInString(t) > 60 {
		return "title must be at most 60 characters"
	}
	if strings.ContainsFunc(t, httpx.Hidden) {
		return "title has characters that cannot be seen"
	}
	return ""
}

type device struct {
	Platform string `json:"platform"`
	Name     string `json:"name"`
}

func (d device) check() string {
	if !slices.Contains([]string{"macos", "ios", "android", "web"}, d.Platform) {
		return "device.platform must be macos, ios, android or web"
	}
	if utf8.RuneCountInString(d.Name) > 100 {
		return "device.name is too long"
	}
	return ""
}

// firstProblem returns the first non empty message.
func firstProblem(msgs ...string) string {
	for _, m := range msgs {
		if m != "" {
			return m
		}
	}
	return ""
}
