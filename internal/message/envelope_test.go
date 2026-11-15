package message

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestReadEnvelope(t *testing.T) {
	b := func(n int) string { return base64.StdEncoding.EncodeToString(make([]byte, n)) }
	kids := map[int64]int64{1: 10, 2: 20}
	env := func(change func(map[string]any)) []byte {
		e := map[string]any{"v": 1, "kid": "10", "nonce": b(24), "ct": b(40), "sig": b(64), "keys": []any{
			map[string]any{"user_id": "1", "kid": "10", "enc": b(80)},
			map[string]any{"user_id": "2", "kid": "20", "enc": b(80)},
		}}
		if change != nil {
			change(e)
		}
		out, _ := json.Marshal(e)
		return out
	}
	stored, keys, err := readEnvelope(env(nil), 1, kids)
	if err != nil || len(keys) != 2 || keys[1].UserID != 2 || keys[1].Kid != 20 || strings.Contains(stored, "keys") || !strings.Contains(stored, `"kid":"10"`) {
		t.Fatalf("good: %s %v %v", stored, keys, err)
	}
	for name, tt := range map[string]struct {
		change  func(map[string]any)
		changed bool
	}{
		"v2":           {func(e map[string]any) { e["v"] = 2 }, false},
		"short nonce":  {func(e map[string]any) { e["nonce"] = b(12) }, false},
		"no sig":       {func(e map[string]any) { delete(e, "sig") }, false},
		"empty ct":     {func(e map[string]any) { e["ct"] = "" }, false},
		"old own kid":  {func(e map[string]any) { e["kid"] = "9" }, true},
		"member left":  {func(e map[string]any) { e["keys"] = e["keys"].([]any)[:1] }, true},
		"stale member": {func(e map[string]any) { e["keys"].([]any)[1].(map[string]any)["kid"] = "19" }, true},
		"outsider":     {func(e map[string]any) { e["keys"].([]any)[1].(map[string]any)["user_id"] = "3" }, true},
		"twice": {func(e map[string]any) {
			e["keys"].([]any)[1] = e["keys"].([]any)[0]
		}, false},
		"short enc": {func(e map[string]any) { e["keys"].([]any)[0].(map[string]any)["enc"] = b(48) }, false},
	} {
		_, _, err := readEnvelope(env(tt.change), 1, kids)
		if err == nil || errors.Is(err, errKeysChanged) != tt.changed {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a sender with no key would seal a message nobody can open, and turn the dm encrypted
	keyless := env(func(e map[string]any) {
		e["kid"] = "0"
		e["keys"] = e["keys"].([]any)[1:]
	})
	if _, _, err := readEnvelope(keyless, 1, map[int64]int64{2: 20}); err == nil || errors.Is(err, errKeysChanged) {
		t.Errorf("keyless sender: %v", err)
	}
	if _, _, err := readEnvelope([]byte("[]"), 1, kids); err == nil {
		t.Error("not an object")
	}
	if _, _, err := readEnvelope(env(func(e map[string]any) { e["nonce"] = "not base64!" }), 1, kids); err == nil || errors.Is(err, errKeysChanged) {
		t.Errorf("nonce not base64: %v", err)
	}
}
