package message

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/budgiechat/budgiechat/model"
)

// An encrypted dm message, v6, base64 throughout. A fresh key K opens ct
// (XChaCha20-Poly1305, 24 byte nonce); kc commits to K. K is sealed to every
// member's current key, one copy each. The sender signs with Ed25519 (64
// bytes); clients check it, the server cannot forge one anyway.
type sealed struct {
	V     int          `json:"v"`
	Kid   string       `json:"kid"` // the sender's
	Nonce string       `json:"nonce"`
	CT    string       `json:"ct"`
	KC    string       `json:"kc"`
	Keys  []sealedCopy `json:"keys"`
	Sig   string       `json:"sig"`
}

// sealedCopy is K sealed to one member's key.
type sealedCopy struct {
	UserID string `json:"user_id"`
	Kid    string `json:"kid"`
	Enc    string `json:"enc"`
}

// encLen is one copy of K: an X-Wing ciphertext (1120), a nonce (24) and K
// sealed with XChaCha20-Poly1305 (32 + 16)
const encLen = 1120 + 24 + 32 + 16

func bytesOf(s string) int {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return -1
	}
	return len(b)
}

// readEnvelope reads the envelope of an encrypted dm message or edit from
// sender. keys is the current key of each active member, nil for one with
// none. The copies must be exactly one per active member at their current
// kid, else errKeysChanged: the client reads the keys again. It returns the
// envelope to store, only its known fields.
func readEnvelope(env []byte, sender int64, keys map[int64]*model.Key) (string, error) {
	var e sealed
	if err := json.Unmarshal(env, &e); err != nil {
		return "", errors.New("e2e is not an envelope")
	}
	own := keys[sender]
	switch {
	case own == nil:
		// the client sealed with a key the server does not have: it reads its keys again
		return "", errKeysChanged
	case e.V != 6:
		return "", errors.New("e2e.v must be 6")
	case bytesOf(e.Nonce) != 24 || bytesOf(e.Sig) != 64 || bytesOf(e.CT) < 16 || bytesOf(e.KC) != 32:
		return "", errors.New("e2e needs a 24 byte nonce, a 64 byte sig, a 32 byte kc and a ct, base64")
	case e.Kid != own.Kid:
		return "", errKeysChanged
	}
	seen := map[int64]bool{}
	for _, c := range e.Keys {
		id, err := strconv.ParseInt(c.UserID, 10, 64)
		if err != nil || strconv.FormatInt(id, 10) != c.UserID || seen[id] || bytesOf(c.Enc) != encLen {
			return "", errors.New("e2e.keys needs one copy per member: a user id, a kid and a 1192 byte enc")
		}
		seen[id] = true
		k, member := keys[id]
		if !member || k == nil || k.Kid != c.Kid {
			return "", errKeysChanged
		}
	}
	for id, k := range keys {
		if k == nil || !seen[id] {
			return "", errKeysChanged
		}
	}
	stored, err := json.Marshal(e)
	return string(stored), err
}
