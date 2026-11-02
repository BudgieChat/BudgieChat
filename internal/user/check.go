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
