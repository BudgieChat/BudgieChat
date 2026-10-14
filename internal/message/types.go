package message

import (
	"encoding/hex"
	"strings"

	"github.com/budgiechat/budgiechat/model"
)

// Message is what clients get.
type Message = model.Message

// canonicalUUID returns the lower case dashed form of a uuid, the form the
// store gives back. It takes the 36 character form or 32 hex digits.
func canonicalUUID(s string) (string, bool) {
	if len(s) == 36 {
		if s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
			return "", false
		}
		s = s[:8] + s[9:13] + s[14:18] + s[19:23] + s[24:]
	}
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 16 {
		return "", false
	}
	h := strings.ToLower(s)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], true
}
