package user

import (
	"github.com/budgiechat/budgiechat/model"

	"bytes"
	"crypto/hpke"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestCred(t *testing.T) {
	salt, key := bytes.Repeat([]byte{1}, saltLen), bytes.Repeat([]byte{2}, keyLen)
	c := newCred(salt, key)
	if got, ok := credSalt(c); !ok || !bytes.Equal(got, salt) || !strings.HasPrefix(c, "v1$") {
		t.Fatalf("cred %q, salt %v", c, got)
	}
	if !credMatches(c, key) || credMatches(c, bytes.Repeat([]byte{3}, keyLen)) {
		t.Fatal("match")
	}
	// an account without a password, or an old bcrypt hash, matches nothing
	for _, bad := range []string{"", "$2a$10$abc", "v2$" + c[3:], "v1$short$x"} {
		if _, ok := credSalt(bad); ok || credMatches(bad, key) {
			t.Errorf("%q has a salt", bad)
		}
	}
	// the made up salt is the same for an email in any ascii case, and differs by secret
	if a, b := fakeSalt("s", "Ada@X.co"), fakeSalt("s", "ada@x.co"); !bytes.Equal(a, b) || len(a) != saltLen {
		t.Fatal("fake salt is not stable")
	}
	if bytes.Equal(fakeSalt("s", "a@x.co"), fakeSalt("t", "a@x.co")) {
		t.Fatal("fake salt ignores the secret")
	}
}

func TestCredsCheck(t *testing.T) {
	b := func(n int) string { return base64.StdEncoding.EncodeToString(make([]byte, n)) }
	good := creds{AuthKey: b(32), Salt: b(16), Key: newKey{Box: b(boxLen), Sign: b(32), Locked: b(136), RecoveryLocked: b(136)}}
	if msg := good.check(); msg != "" {
		t.Fatal(msg)
	}
	for name, c := range map[string]creds{
		"short key":   {AuthKey: b(31), Salt: b(16), Key: good.Key},
		"salt":        {AuthKey: b(32), Salt: b(8), Key: good.Key},
		"no locked":   {AuthKey: b(32), Salt: b(16), Key: newKey{Box: b(boxLen), Sign: b(32)}},
		"huge locked": {AuthKey: b(32), Salt: b(16), Key: newKey{Box: b(boxLen), Sign: b(32), Locked: b(maxLocked + 1)}},
		"url base64":  {AuthKey: "-_" + b(32)[2:], Salt: b(16), Key: good.Key},
		"x25519 box":  {AuthKey: b(32), Salt: b(16), Key: newKey{Box: b(32), Sign: b(32), Locked: b(136)}},
		"no recovery": {AuthKey: b(32), Salt: b(16), Key: newKey{Box: b(boxLen), Sign: b(32), Locked: b(136)}},
	} {
		if c.check() == "" {
			t.Errorf("%s passed", name)
		}
	}
}

// testdata/authkey.json is shared with the web client, which derives the same
// key with libsodium: both sides must agree on the kdf.
func TestAuthKey(t *testing.T) {
	b, err := os.ReadFile("testdata/authkey.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Password string `json:"password"`
		Salt     []byte `json:"salt"`
		AuthKey  []byte `json:"auth_key"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if got := AuthKey(v.Password, v.Salt); !bytes.Equal(got, v.AuthKey) {
		t.Fatalf("got %x, want %x", got, v.AuthKey)
	}
}

// A password typed with combining marks is the same password.
func TestAuthKeyNFC(t *testing.T) {
	salt := bytes.Repeat([]byte{1}, saltLen)
	if !bytes.Equal(AuthKey("\u00e7i\u00e7ek", salt), AuthKey("c\u0327ic\u0327ek", salt)) {
		t.Fatal("composed and decomposed give different keys")
	}
}

// testdata/credentials.json was made by Credentials; the web client opens its
// locked keys, so both sides seal them the same way.
func TestCredentials(t *testing.T) {
	c, code := Credentials("correct horse ☕")
	if len(code) != 26+6 || code[4] != '-' {
		t.Fatalf("code: %q", code)
	}
	if msg := c.check(); msg != "" {
		t.Fatal(msg)
	}
	salt, _ := base64.StdEncoding.DecodeString(c.Salt)
	if !credMatches(c.cred(), AuthKey("correct horse ☕", salt)) {
		t.Fatal("auth_key does not match the salt")
	}
	b, err := os.ReadFile("testdata/credentials.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Password string `json:"password"`
		Kid      string `json:"kid"`
		creds
	}
	if err := json.Unmarshal(b, &v); err != nil || v.check() != "" {
		t.Fatalf("vector: %v", err)
	}
	salt, _ = base64.StdEncoding.DecodeString(v.Salt)
	if !credMatches(v.cred(), AuthKey(v.Password, salt)) {
		t.Fatal("vector auth_key")
	}
	// the web client makes the same kid for the same key
	if model.KeyID(v.Key.Box, v.Key.Sign) != v.Kid {
		t.Fatal("vector kid")
	}
}

// testdata/xwing.json comes from libsodium's crypto_kem_xwing_seed_keypair: Go's
// X-Wing must give the same public key for a seed, or clients cannot open what
// chat credentials made.
func TestXWingSeed(t *testing.T) {
	b, err := os.ReadFile("testdata/xwing.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Seed []byte `json:"seed"`
		Box  []byte `json:"box"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	k, err := hpke.MLKEM768X25519().NewPrivateKey(v.Seed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(k.PublicKey().Bytes(), v.Box) {
		t.Fatal("go and libsodium give different x-wing keys")
	}
}
