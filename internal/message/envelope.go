package message

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/budgiechat/budgiechat/model"
)

// An encrypted dm message, base64 throughout: the message key opens ct
// (XChaCha20-Poly1305 with a 24 byte nonce); each member gets the message key
// sealed to their box key (crypto_box_seal: 32 + 48 bytes); the sender signs
// with Ed25519 (64 bytes).
type sealed struct {
	V     int    `json:"v"`
	Kid   string `json:"kid"` // the sender's
	Nonce string `json:"nonce"`
	CT    string `json:"ct"`
	Sig   string `json:"sig"`
	Keys  []struct {
		UserID string `json:"user_id"`
		Kid    string `json:"kid"`
		Enc    string `json:"enc"`
	} `json:"keys"`
}

func bytesOf(s string) int {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return -1
	}
	return len(b)
}

// readEnvelope reads the envelope of an encrypted dm message or edit from sender.
// kids is the newest kid of every member with a key. It returns the envelope
// to store, without its keys, and the keys. The signature is not checked here:
// clients do, the server cannot forge one anyway.
func readEnvelope(env []byte, sender int64, kids map[int64]int64) (string, []model.MessageKey, error) {
	var e sealed
	if err := json.Unmarshal(env, &e); err != nil {
		return "", nil, errors.New("e2e is not an envelope")
	}
	own, hasKey := kids[sender]
	switch {
	case !hasKey:
		// nobody could open it, and the dm would take no plain text after it
		return "", nil, errors.New("you have no key to send encrypted messages with")
	case e.V != 1:
		return "", nil, errors.New("e2e.v must be 1")
	case bytesOf(e.Nonce) != 24 || bytesOf(e.Sig) != 64 || bytesOf(e.CT) < 16:
		return "", nil, errors.New("e2e needs a 24 byte nonce, a 64 byte sig and a ct, base64")
	case e.Kid != strconv.FormatInt(own, 10):
		return "", nil, errKeysChanged
	case len(e.Keys) != len(kids):
		return "", nil, fmt.Errorf("%w: e2e.keys must have one key for each member", errKeysChanged)
	}
	keys := make([]model.MessageKey, 0, len(e.Keys))
	seen := map[int64]bool{}
	for _, k := range e.Keys {
		user, err1 := strconv.ParseInt(k.UserID, 10, 64)
		kid, err2 := strconv.ParseInt(k.Kid, 10, 64)
		if err1 != nil || err2 != nil || seen[user] || bytesOf(k.Enc) != 80 {
			return "", nil, errors.New("e2e.keys needs a user_id, a kid and an 80 byte enc for each member, once")
		}
		if cur, ok := kids[user]; !ok || cur != kid {
			return "", nil, errKeysChanged
		}
		seen[user] = true
		keys = append(keys, model.MessageKey{UserID: user, Kid: kid, Enc: k.Enc})
	}
	stored, err := json.Marshal(map[string]any{"v": e.V, "kid": e.Kid, "nonce": e.Nonce, "ct": e.CT, "sig": e.Sig})
	return string(stored), keys, err
}
