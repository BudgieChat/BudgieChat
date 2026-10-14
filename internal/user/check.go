package user

import (
	"net/mail"
	"slices"
	"unicode/utf8"
)

// Each check returns a message for the client, or "" when the value is fine.

func checkEmail(e string) string {
	a, err := mail.ParseAddress(e)
	if err != nil || a.Address != e || len(e) > 254 {
		return "email is not valid"
	}
	return ""
}

func checkPassword(p string) string {
	if len(p) < 8 || len(p) > 72 { // bcrypt reads 72 bytes at most
		return "password must be 8 to 72 bytes"
	}
	return ""
}

func checkName(n string) string {
	if n == "" || utf8.RuneCountInString(n) > 80 {
		return "name must be 1 to 80 characters"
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
