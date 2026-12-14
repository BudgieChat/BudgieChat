package user

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/blake2b"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/text/unicode/norm"
)

// The server never sees a password. A client runs it through kdf with the
// account's salt and sends the result, auth_key; a second key from the same
// run, which never leaves the client, seals the user's secret keys.
// users.password_hash keeps "v1$<salt>$<sha256 of auth_key>": auth_key already
// costs an argon2id run per guess, so bcrypt on top adds nothing. v1 fixes kdf.
var kdf = map[string]any{"alg": "argon2id13", "ops": 3, "mem": 64 << 20}

const saltLen, keyLen = 16, 32

// boxLen is an X-Wing public key (ML-KEM-768 + X25519); its secret is a 32 byte seed
const boxLen = 1216

// sealed secret keys: a nonce, both keys and a tag fit well under this
const maxLocked = 512

// AuthKey is what a client sends for a password: argon2id with v1's kdf gives
// a master key, keyed blake2b of "budgie auth" under it is auth_key ("budgie dm"
// gives dm_key, which seals the secret keys). Clients run this themselves with
// libsodium's crypto_pwhash and crypto_generichash; the load tools use this one.
func AuthKey(password string, salt []byte) []byte {
	a, _ := derive(password, salt)
	return a
}

func derive(password string, salt []byte) (authKey, dmKey []byte) {
	// clients take the password in NFC too, so "ç" typed either way is the same password
	master := argon2.IDKey([]byte(norm.NFC.String(password)), salt, 3, 64<<10, 1, 32)
	keyed := func(s string) []byte {
		h, _ := blake2b.New256(master)
		h.Write([]byte(s))
		return h.Sum(nil)
	}
	return keyed("budgie auth"), keyed("budgie dm")
}

// Credentials makes what a client sends for a new password: auth_key, a salt
// and a new key pair whose secret keys dm_key and a new recovery code seal,
// like the web client's credentials(). It returns the code to show too.
// install.sh's terminal setup has no browser, so the binary does it: chat credentials.
func Credentials(password string) (creds, string) {
	random := func(n int) []byte {
		b := make([]byte, n)
		rand.Read(b)
		return b
	}
	salt := random(saltLen)
	authKey, dmKey := derive(password, salt)
	// the seed is the secret key, as in libsodium's crypto_kem_xwing_seed_keypair
	seed := random(32)
	box, err := hpke.MLKEM768X25519().NewPrivateKey(seed)
	if err != nil {
		panic(err)
	}
	signPub, signKey, _ := ed25519.GenerateKey(rand.Reader)
	aead, _ := chacha20poly1305.NewX(dmKey)
	nonce := random(aead.NonceSize())
	secret := append(seed, signKey...)
	locked := aead.Seal(nonce, nonce, secret, []byte("budgie key v1"))
	raw := random(16)
	raec, _ := chacha20poly1305.NewX(RecoveryKey(raw))
	rnonce := random(raec.NonceSize())
	enc := base64.StdEncoding.EncodeToString
	return creds{AuthKey: enc(authKey), Salt: enc(salt),
		Key: newKey{Box: enc(box.PublicKey().Bytes()), Sign: enc(signPub), Locked: enc(locked),
			RecoveryLocked: enc(raec.Seal(rnonce, rnonce, secret, []byte("budgie key v1")))}}, RecoveryCode(raw)
}

// crockford is Crockford's base32 alphabet.
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// RecoveryCode writes 16 random bytes as 26 characters of Crockford base32
// (the last 2 bits zero) in groups of 4.
func RecoveryCode(raw []byte) string {
	var out []byte
	var acc, bits uint
	for _, b := range raw {
		acc, bits = acc<<8|uint(b), bits+8
		for bits >= 5 {
			bits -= 5
			out = append(out, crockford[acc>>bits&31])
		}
	}
	out = append(out, crockford[acc<<(5-bits)&31])
	var groups []string
	for i := 0; i < len(out); i += 4 {
		groups = append(groups, string(out[i:min(i+4, len(out))]))
	}
	return strings.Join(groups, "-")
}

// RecoveryKey is the key a recovery code seals the secret keys with: BLAKE2b
// of "budgie recovery v1" keyed with the code's 16 bytes. The code is random,
// so it needs no argon2.
func RecoveryKey(raw []byte) []byte {
	h, _ := blake2b.New256(raw)
	h.Write([]byte("budgie recovery v1"))
	return h.Sum(nil)
}

func newCred(salt, authKey []byte) string {
	sum := sha256.Sum256(authKey)
	return "v1$" + base64.StdEncoding.EncodeToString(salt) + "$" + hex.EncodeToString(sum[:])
}

// credSalt is the salt of a credential; false for an account without a password.
func credSalt(cred string) ([]byte, bool) {
	parts := strings.Split(cred, "$")
	if len(parts) != 3 || parts[0] != "v1" {
		return nil, false
	}
	return b64(parts[1], saltLen)
}

func credMatches(cred string, authKey []byte) bool {
	salt, ok := credSalt(cred)
	return ok && subtle.ConstantTimeCompare([]byte(newCred(salt, authKey)), []byte(cred)) == 1
}

// fakeSalt is the salt prelogin gives an email without a password: always the
// same for it, and unlike any other without the secret.
func fakeSalt(secret, email string) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("prelogin\x00" + asciiLower(email)))
	return m.Sum(nil)[:saltLen]
}

// b64 decodes standard base64 of n bytes; n < 0 takes 1 to maxLocked bytes.
func b64(s string, n int) ([]byte, bool) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || n >= 0 && len(b) != n || n < 0 && (len(b) == 0 || len(b) > maxLocked) {
		return nil, false
	}
	return b, true
}

// newKey is a key pair a client made: public keys and the sealed secret keys.
type newKey struct {
	Box            string `json:"box"`
	Sign           string `json:"sign"`
	Locked         string `json:"locked"`
	RecoveryLocked string `json:"recovery_locked"` // the same secret keys, sealed by the recovery code
}

// creds is what a client sends when it sets a password.
type creds struct {
	AuthKey string `json:"auth_key"`
	Salt    string `json:"salt"`
	Key     newKey `json:"key"`
}

func (c creds) check() string {
	_, a := b64(c.AuthKey, keyLen)
	_, s := b64(c.Salt, saltLen)
	_, box := b64(c.Key.Box, boxLen)
	_, sign := b64(c.Key.Sign, keyLen)
	_, locked := b64(c.Key.Locked, -1)
	_, recovery := b64(c.Key.RecoveryLocked, -1)
	switch {
	case !a:
		return "auth_key must be 32 bytes, base64"
	case !s:
		return "salt must be 16 bytes, base64"
	case !box || !sign || !locked || !recovery:
		return "key must have a 1216 byte box, a 32 byte sign, locked and recovery_locked, base64"
	}
	return ""
}

// cred is the credential to store; c.check() passed.
func (c creds) cred() string {
	a, _ := b64(c.AuthKey, keyLen)
	s, _ := b64(c.Salt, saltLen)
	return newCred(s, a)
}
