package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/pro"
)

// fakePro takes "ok:<uid>:<expires, RFC 3339>" as a signed license for encrypted dms.
type fakePro struct{}

func (fakePro) Verify(file []byte, uid string) (pro.License, error) {
	p := strings.Split(string(file), "|")
	if len(p) != 3 || p[0] != "ok" || p[1] != uid {
		return pro.License{}, errors.New("not a license for this workspace")
	}
	end, _ := time.Parse(time.RFC3339, p[2])
	return pro.License{Workspace: uid, Plan: "pro", Features: []string{"encrypted_dms", "focus_mode"}, ExpiresAt: end}, nil
}

// Focus is quiet for the first hour of dnd, then a break for an hour.
func (fakePro) Focus(since, now time.Time) (bool, time.Time) {
	if now.Sub(since) < time.Hour {
		return true, since.Add(time.Hour)
	}
	return false, since.Add(2 * time.Hour)
}

// Routes gives one endpoint to read and one to write.
func (fakePro) Routes(pro.Host) map[string]http.HandlerFunc {
	ok := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }
	return map[string]http.HandlerFunc{"GET /api/pro-test": ok, "POST /api/pro-test": ok}
}

// Check is a short Check of the Pro module: one key per member with their newest kid.

func (fakePro) Check(env []byte, sender int64, kids map[int64]int64) (string, []model.MessageKey, error) {
	var e struct {
		V    int    `json:"v"`
		Kid  string `json:"kid"`
		CT   string `json:"ct"`
		Keys []struct {
			UserID string `json:"user_id"`
			Kid    string `json:"kid"`
			Enc    string `json:"enc"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(env, &e); err != nil || e.V != 1 {
		return "", nil, errors.New("not an envelope")
	}
	if e.Kid != strconv.FormatInt(kids[sender], 10) || len(e.Keys) != len(kids) {
		return "", nil, pro.ErrKeysChanged
	}
	var keys []model.MessageKey
	for _, k := range e.Keys {
		user, _ := strconv.ParseInt(k.UserID, 10, 64)
		kid, _ := strconv.ParseInt(k.Kid, 10, 64)
		if kids[user] != kid {
			return "", nil, pro.ErrKeysChanged
		}
		keys = append(keys, model.MessageKey{UserID: user, Kid: kid, Enc: k.Enc})
	}
	stored, _ := json.Marshal(map[string]any{"v": 1, "kid": e.Kid, "ct": e.CT})
	return string(stored), keys, nil
}

func TestLicenseUpload(t *testing.T) {
	t.Parallel()
	srv, _ := newServerPro(t, fakePro{})
	admin := setup(t, srv)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	if me["license"] != nil || me["pro_build"] != true {
		t.Fatalf("before: %v %v", me["license"], me["pro_build"])
	}
	uid := me["workspace"].(map[string]any)["uid"].(string)
	conn := dial(t, srv, admin)

	if code, out := call(t, srv, "PUT", "/api/admin/license", admin, map[string]any{"license": "ok|someone else|2099-01-01T00:00:00Z"}); code != 400 || out["error"] != "invalid_license" {
		t.Fatalf("other workspace: %d %v", code, out)
	}
	code, out := call(t, srv, "PUT", "/api/admin/license", admin, map[string]any{"license": " ok|" + uid + "|2099-01-01T00:00:00Z\n"})
	if code != 200 || out["license"].(map[string]any)["on"] != true {
		t.Fatalf("upload: %d %v", code, out)
	}
	if e := next(t, conn); e["type"] != "license.updated" {
		t.Fatalf("event: %v", e)
	}
	if _, me = call(t, srv, "GET", "/api/me", admin, nil); me["license"].(map[string]any)["plan"] != "pro" {
		t.Fatalf("me: %v", me["license"])
	}
	// an old license still loads; it is just off after the grace period
	call(t, srv, "PUT", "/api/admin/license", admin, map[string]any{"license": "ok|" + uid + "|2020-01-01T00:00:00Z"})
	if _, me = call(t, srv, "GET", "/api/me", admin, nil); me["license"].(map[string]any)["on"] != false {
		t.Fatalf("expired: %v", me["license"])
	}
	if code, out := call(t, srv, "PUT", "/api/admin/license", admin, map[string]any{"license": ""}); code != 200 || out["license"] != nil {
		t.Fatalf("remove: %d %v", code, out)
	}
}

// The Pro module's writes share the user's write limit; reads do not.
func TestProRoutes(t *testing.T) {
	t.Parallel()
	srv, _ := newServerPro(t, fakePro{})
	admin := setup(t, srv)
	if code, _ := call(t, srv, "POST", "/api/pro-test", "", nil); code != 401 {
		t.Fatalf("no session: %d", code)
	}
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"write.burst": 1, "write.per_min": 1})
	if code, _ := call(t, srv, "POST", "/api/pro-test", admin, nil); code != 204 {
		t.Fatalf("write: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/pro-test", admin, nil); code != 429 {
		t.Fatalf("over the limit: %d", code)
	}
	if code, _ := call(t, srv, "GET", "/api/pro-test", admin, nil); code != 204 {
		t.Fatalf("read: %d", code)
	}
}

// The open source build takes no license and says why.
func TestLicenseWithoutPro(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	if _, me := call(t, srv, "GET", "/api/me", admin, nil); me["pro_build"] != false {
		t.Fatalf("pro_build: %v", me["pro_build"])
	}
	code, out := call(t, srv, "PUT", "/api/admin/license", admin, map[string]any{"license": "ok|x|2099-01-01T00:00:00Z"})
	if code != 400 || !strings.Contains(out["message"].(string), "no Pro code") {
		t.Fatalf("got %d %v", code, out)
	}
}
