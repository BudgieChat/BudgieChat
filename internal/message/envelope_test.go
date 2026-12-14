package message

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/model"
)

func TestReadEnvelope(t *testing.T) {
	b := func(n int) string { return base64.StdEncoding.EncodeToString(make([]byte, n)) }
	a, c := &model.Key{Kid: strings.Repeat("a", 32)}, &model.Key{Kid: strings.Repeat("c", 32)}
	keys := map[int64]*model.Key{10: a, 20: c}
	cp := func(id, kid string) map[string]any { return map[string]any{"user_id": id, "kid": kid, "enc": b(1192)} }
	env := func(change func(map[string]any)) []byte {
		e := map[string]any{"v": 6, "kid": a.Kid, "nonce": b(24), "ct": b(40), "kc": b(32), "sig": b(64),
			"keys": []any{cp("10", a.Kid), cp("20", c.Kid)}}
		if change != nil {
			change(e)
		}
		out, _ := json.Marshal(e)
		return out
	}
	stored, err := readEnvelope(env(func(e map[string]any) { e["x"] = 1 }), 10, keys)
	if err != nil || strings.Contains(stored, `"x"`) || !strings.Contains(stored, `"kc"`) {
		t.Fatalf("good: %s %v", stored, err)
	}
	for name, tt := range map[string]struct {
		change  func(map[string]any)
		changed bool
	}{
		"v3":          {func(e map[string]any) { e["v"] = 3 }, false},
		"short nonce": {func(e map[string]any) { e["nonce"] = b(12) }, false},
		"no sig":      {func(e map[string]any) { delete(e, "sig") }, false},
		"empty ct":    {func(e map[string]any) { e["ct"] = "" }, false},
		"short kc":    {func(e map[string]any) { e["kc"] = b(16) }, false},
		"twice":       {func(e map[string]any) { e["keys"] = []any{cp("10", a.Kid), cp("20", c.Kid), cp("20", c.Kid)} }, false},
		"padded id":   {func(e map[string]any) { e["keys"] = []any{cp("010", a.Kid), cp("20", c.Kid)} }, false},
		"old own kid": {func(e map[string]any) { e["kid"] = c.Kid }, true},
		"one missing": {func(e map[string]any) { e["keys"] = []any{cp("10", a.Kid)} }, true},
		"wrong kid":   {func(e map[string]any) { e["keys"] = []any{cp("10", a.Kid), cp("20", a.Kid)} }, true},
		"a stranger":  {func(e map[string]any) { e["keys"] = []any{cp("10", a.Kid), cp("20", c.Kid), cp("30", c.Kid)} }, true},
	} {
		_, err := readEnvelope(env(tt.change), 10, keys)
		if err == nil || errors.Is(err, errKeysChanged) != tt.changed {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a member with no key: nothing can be sealed to them
	if _, err := readEnvelope(env(nil), 10, map[int64]*model.Key{10: a, 20: c, 30: nil}); !errors.Is(err, errKeysChanged) {
		t.Errorf("keyless member: %v", err)
	}
	// a sender the server has no key for reads its keys again
	if _, err := readEnvelope(env(nil), 10, map[int64]*model.Key{10: nil, 20: c}); !errors.Is(err, errKeysChanged) {
		t.Errorf("keyless sender: %v", err)
	}
	if _, err := readEnvelope([]byte("[]"), 10, keys); err == nil {
		t.Error("not an object")
	}
}

// the kid is the same for the same key on every client
func TestKeyID(t *testing.T) {
	box := base64.StdEncoding.EncodeToString(make([]byte, 1216))
	sign := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if got := model.KeyID(box, sign); len(got) != 32 || got != model.KeyID(box, sign) {
		t.Fatalf("kid: %q", got)
	}
	if model.KeyID(box, base64.StdEncoding.EncodeToString(make([]byte, 31))) == model.KeyID(box, sign) {
		t.Fatal("another key, the same kid")
	}
	if model.KeyID("not base64!", sign) != "" {
		t.Fatal("bad base64 makes a kid")
	}
}
