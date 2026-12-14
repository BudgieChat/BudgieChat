// Package releasekey signs and checks a release's SHA256SUMS with two schemes at once,
// ed25519 and ML-DSA-65. A release counts only when both signatures hold, so breaking
// one scheme, ed25519 by a quantum computer for one, is not enough to ship a binary.
// Both keys come from one 32 byte seed: the release key the maintainer keeps offline.
package releasekey

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// SeedSize is the release key's length in bytes.
const SeedSize = 32

// signs only release sums: an ML-DSA signature made for anything else fails here
var opts = &mldsa.Options{Context: "budgie release SHA256SUMS"}

var errBad = errors.New("the signature does not hold")

// NewSeed makes a release key.
func NewSeed() []byte {
	seed := make([]byte, SeedSize)
	rand.Read(seed)
	return seed
}

// derive turns the seed into the two private keys, each with its own label.
func derive(seed []byte) (ed25519.PrivateKey, *mldsa.PrivateKey, error) {
	if len(seed) != SeedSize {
		return nil, nil, errors.New("a release key is 32 bytes")
	}
	edSeed, err := hkdf.Key(sha256.New, seed, nil, "budgie release ed25519", ed25519.SeedSize)
	if err != nil {
		return nil, nil, err
	}
	mlSeed, err := hkdf.Key(sha256.New, seed, nil, "budgie release ml-dsa-65", mldsa.PrivateKeySize)
	if err != nil {
		return nil, nil, err
	}
	ml, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), mlSeed)
	if err != nil {
		return nil, nil, err
	}
	return ed25519.NewKeyFromSeed(edSeed), ml, nil
}

// PublicKey is what a binary embeds: the ed25519 and the ML-DSA-65 key, base64, a space between.
func PublicKey(seed []byte) (string, error) {
	ed, ml, err := derive(seed)
	if err != nil {
		return "", err
	}
	b64 := base64.StdEncoding.EncodeToString
	return b64(ed.Public().(ed25519.PublicKey)) + " " + b64(ml.PublicKey().Bytes()), nil
}

// Sign makes the .sig file of msg: a line for each scheme.
func Sign(seed, msg []byte) ([]byte, error) {
	ed, ml, err := derive(seed)
	if err != nil {
		return nil, err
	}
	mlSig, err := ml.Sign(nil, msg, opts)
	if err != nil {
		return nil, err
	}
	b64 := base64.StdEncoding.EncodeToString
	return []byte("ed25519 " + b64(ed25519.Sign(ed, msg)) + "\nml-dsa-65 " + b64(mlSig) + "\n"), nil
}

// Key is a release public key.
type Key struct {
	ed ed25519.PublicKey
	ml *mldsa.PublicKey
}

// ParseKey reads what PublicKey writes.
func ParseKey(s string) (Key, error) {
	a, b, ok := strings.Cut(strings.TrimSpace(s), " ")
	ed, err1 := base64.StdEncoding.DecodeString(a)
	mlb, err2 := base64.StdEncoding.DecodeString(b)
	if !ok || err1 != nil || err2 != nil || len(ed) != ed25519.PublicKeySize {
		return Key{}, errors.New("not a release public key")
	}
	ml, err := mldsa.NewPublicKey(mldsa.MLDSA65(), mlb)
	if err != nil {
		return Key{}, errors.New("not a release public key")
	}
	return Key{ed: ed, ml: ml}, nil
}

// Verify checks a .sig file against msg: both lines, in their order, and nothing else.
func (k Key) Verify(msg, sig []byte) error {
	if k.ml == nil {
		return errBad
	}
	lines := strings.Split(strings.TrimSuffix(string(sig), "\n"), "\n")
	if len(lines) != 2 {
		return errBad
	}
	edLine, ok1 := strings.CutPrefix(lines[0], "ed25519 ")
	mlLine, ok2 := strings.CutPrefix(lines[1], "ml-dsa-65 ")
	edSig, err1 := base64.StdEncoding.DecodeString(edLine)
	mlSig, err2 := base64.StdEncoding.DecodeString(mlLine)
	if !ok1 || !ok2 || err1 != nil || err2 != nil {
		return errBad
	}
	if !ed25519.Verify(k.ed, msg, edSig) || mldsa.Verify(k.ml, msg, mlSig, opts) != nil {
		return errBad
	}
	return nil
}
