package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"net/http/httptest"
	"testing"
)

// authKey stands in for the client's argon2id run: the server only compares
// what it gets, so any 32 bytes made from the password do.
func authKey(password string) string {
	sum := sha256.Sum256([]byte(password))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func b64(n int) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, n)) }

var (
	testSalt = b64(16)
	testKey  = map[string]string{"box": b64(1216), "sign": b64(32), "locked": b64(136), "recovery_locked": b64(136)}
)

// freshKey is a key pair with a box no one else has, so its kid is new.
func freshKey() map[string]string {
	return map[string]string{"box": randB64(1216), "sign": b64(32), "locked": b64(136), "recovery_locked": b64(136)}
}

// logIn logs in from another device and returns its token.
func logIn(t *testing.T, srv *httptest.Server, email, password string) string {
	t.Helper()
	code, out := call(t, srv, "POST", "/api/login", "", map[string]any{"email": email, "auth_key": authKey(password), "device": app})
	if code != 200 {
		t.Fatalf("login: %d %v", code, out)
	}
	return out["token"].(string)
}
