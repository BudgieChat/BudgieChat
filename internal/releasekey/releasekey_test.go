package releasekey

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
)

func key(t *testing.T, seed []byte) Key {
	t.Helper()
	pub, err := PublicKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ParseKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func sign(t *testing.T, seed, msg []byte) []byte {
	t.Helper()
	sig, err := Sign(seed, msg)
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func TestSignVerify(t *testing.T) {
	seed, other := NewSeed(), NewSeed()
	msg := []byte("version 1.2.3\nabc  budgie-linux-arm64\n")
	sig := sign(t, seed, msg)
	if err := key(t, seed).Verify(msg, sig); err != nil {
		t.Fatal(err)
	}
	if key(t, other).Verify(msg, sig) == nil {
		t.Fatal("another key took the signature")
	}
	if key(t, seed).Verify([]byte("version 9.9.9\n"), sig) == nil {
		t.Fatal("a changed SHA256SUMS passed")
	}
	if (Key{}).Verify(msg, sig) == nil {
		t.Fatal("the zero key passed")
	}
}

// one good line is not enough: each scheme must hold on its own
func TestBothSchemes(t *testing.T) {
	seed, other := NewSeed(), NewSeed()
	msg := []byte("sums")
	mine := strings.Split(string(sign(t, seed, msg)), "\n")
	theirs := strings.Split(string(sign(t, other, msg)), "\n")
	k := key(t, seed)
	for name, sig := range map[string]string{
		"ed25519 only":           mine[0] + "\n",
		"ml-dsa only":            mine[1] + "\n",
		"their ml-dsa line":      mine[0] + "\n" + theirs[1] + "\n",
		"their ed25519 line":     theirs[0] + "\n" + mine[1] + "\n",
		"swapped lines":          mine[1] + "\n" + mine[0] + "\n",
		"a third line":           mine[0] + "\n" + mine[1] + "\nextra\n",
		"bad base64":             "ed25519 !!\n" + mine[1] + "\n",
		"empty":                  "",
		"old single ed25519 sig": base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)) + "\n",
	} {
		if k.Verify(msg, []byte(sig)) == nil {
			t.Errorf("%s passed", name)
		}
	}
}

// the same seed always gives the same public key, which binaries embed
func TestSeedIsTheKey(t *testing.T) {
	seed := bytes.Repeat([]byte{7}, SeedSize)
	a, err1 := PublicKey(seed)
	b, err2 := PublicKey(bytes.Clone(seed))
	if err1 != nil || err2 != nil || a != b {
		t.Fatalf("%v %v %q %q", err1, err2, a[:20], b[:20])
	}
	if c, _ := PublicKey(NewSeed()); c == a {
		t.Fatal("two seeds, one key")
	}
	if _, err := PublicKey(seed[:31]); err == nil {
		t.Fatal("a short seed made a key")
	}
	if _, err := Sign(seed[:31], []byte("x")); err == nil {
		t.Fatal("a short seed signed")
	}
}

func TestParseKey(t *testing.T) {
	good, _ := PublicKey(NewSeed())
	ed, ml, _ := strings.Cut(good, " ")
	for _, s := range []string{"", ed, ed + " ", "x " + ml, ed + " x", ed[:10] + " " + ml, ed + " " + ml[:100]} {
		if _, err := ParseKey(s); err == nil {
			t.Errorf("%.30q parsed", s)
		}
	}
	if _, err := ParseKey(" " + good + "\n"); err != nil {
		t.Fatal(err)
	}
}
