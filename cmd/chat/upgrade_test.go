package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/internal/releasekey"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
)

// fakeRelease serves a signed release folder; edit changes the files before they are served.
func fakeRelease(t *testing.T, ver string, edit func(files map[string]string)) release {
	t.Helper()
	seed := releasekey.NewSeed()
	key := mustKey(t, seed)
	bin := "new binary " + ver
	sum := sha256.Sum256([]byte(bin))
	sums := "version " + ver + "\n" + hex.EncodeToString(sum[:]) + "  budgie-linux-arm64\n"
	sig, err := releasekey.Sign(seed, []byte(sums))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"SHA256SUMS":         sums,
		"SHA256SUMS.sig":     string(sig),
		"budgie-linux-arm64": bin,
	}
	if edit != nil {
		edit(files)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[strings.TrimPrefix(r.URL.Path, "/dl/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(b))
	}))
	t.Cleanup(srv.Close)
	return release{base: srv.URL + "/dl", key: key, client: srv.Client()}
}

func mustKey(t *testing.T, seed []byte) releasekey.Key {
	t.Helper()
	pub, err := releasekey.PublicKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	key, err := releasekey.ParseKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func fakeExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "budgie")
	if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpgradeInstallsNewer(t *testing.T) {
	r := fakeRelease(t, "1.2.0", nil)
	exe := fakeExe(t)
	next, err := r.install(context.Background(), exe, "budgie-linux-arm64", "1.1.9")
	if err != nil || next != "1.2.0" {
		t.Fatalf("install = %q, %v", next, err)
	}
	if got := read(t, exe); got != "new binary 1.2.0" {
		t.Fatalf("exe = %q", got)
	}
	if got := read(t, exe+".prev"); got != "old binary" {
		t.Fatalf("prev = %q", got)
	}
	if fi, _ := os.Stat(exe); fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	// nothing left behind in the folder
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), ".budgie-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestUpgradeDevTakesAnyRelease(t *testing.T) {
	r := fakeRelease(t, "0.1.0", nil)
	if next, err := r.install(context.Background(), fakeExe(t), "budgie-linux-arm64", "dev"); err != nil || next != "0.1.0" {
		t.Fatalf("install = %q, %v", next, err)
	}
}

func TestUpgradeRefuses(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		ver, current, want string
		edit               func(map[string]string)
	}{
		"same version is a no-op": {ver: "1.2.0", current: "1.2.0"},
		"older release":           {ver: "1.1.0", current: "1.2.0", want: "older"},
		"bad signature": {ver: "1.3.0", current: "1.2.0", want: "not signed",
			edit: func(f map[string]string) { f["SHA256SUMS"] = strings.Replace(f["SHA256SUMS"], "1.3.0", "9.9.9", 1) }},
		"only the ed25519 line": {ver: "1.3.0", current: "1.2.0", want: "not signed",
			edit: func(f map[string]string) { f["SHA256SUMS.sig"], _, _ = strings.Cut(f["SHA256SUMS.sig"], "\n") }},
		"no signature": {ver: "1.3.0", current: "1.2.0", want: "404",
			edit: func(f map[string]string) { delete(f, "SHA256SUMS.sig") }},
		"binary does not match": {ver: "1.3.0", current: "1.2.0", want: "does not match",
			edit: func(f map[string]string) { f["budgie-linux-arm64"] = "evil" }},
	} {
		t.Run(name, func(t *testing.T) {
			r := fakeRelease(t, c.ver, c.edit)
			exe := fakeExe(t)
			next, err := r.install(ctx, exe, "budgie-linux-arm64", c.current)
			if c.want == "" {
				if err != nil || next != "" {
					t.Fatalf("install = %q, %v", next, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if got := read(t, exe); got != "old binary" {
				t.Fatalf("exe changed: %q", got)
			}
		})
	}
}

func TestUpgradeOtherKey(t *testing.T) {
	r := fakeRelease(t, "1.3.0", nil)
	r.key = mustKey(t, releasekey.NewSeed())
	if _, err := r.install(context.Background(), fakeExe(t), "budgie-linux-arm64", "1.2.0"); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("err = %v", err)
	}
}

func TestUpgradeNeedsHTTPS(t *testing.T) {
	r := release{base: "http://example.com/dl"}
	if _, err := r.install(context.Background(), fakeExe(t), "budgie-linux-arm64", "1.2.0"); err == nil || !strings.Contains(err.Error(), "not https") {
		t.Fatalf("err = %v", err)
	}
}

func TestVersions(t *testing.T) {
	a, _ := parseVersion("1.10.0")
	b, _ := parseVersion("v1.9.3")
	if cmpVersion(a, b) != 1 || cmpVersion(b, a) != -1 || cmpVersion(a, a) != 0 {
		t.Fatal("1.10.0 should be newer than 1.9.3")
	}
	for _, s := range []string{"", "dev", "1.2", "1.2.x", "1.-2.3"} {
		if _, ok := parseVersion(s); ok {
			t.Errorf("parseVersion(%q) ok", s)
		}
	}
}

func TestBinaryName(t *testing.T) {
	for in, want := range map[[3]string]string{
		{"linux", "amd64", ""}:  "budgie-linux-amd64",
		{"linux", "arm64", ""}:  "budgie-linux-arm64",
		{"linux", "arm", "7"}:   "budgie-linux-armv7",
		{"linux", "arm", "6"}:   "budgie-linux-armv6",
		{"darwin", "arm64", ""}: "",
		{"linux", "arm", "5"}:   "",
	} {
		got, err := binaryName(in[0], in[1], in[2])
		if got != want || (want == "") != (err != nil) {
			t.Errorf("binaryName%v = %q, %v", in, got, err)
		}
	}
}

// a Pro build goes to Budgie Cloud with the key and secret of the workspace that has a key
func TestProChannel(t *testing.T) {
	old := proRevision
	t.Cleanup(func() { proRevision = old })
	proRevision = "abc123"
	dir := t.TempDir()
	t.Setenv("BUDGIE_URL", "")
	t.Setenv("DATA_DIR", dir)
	t.Setenv("PUSH_RELAY_URL", "https://cloud.example.com/")
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(dir, "budgie.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.Workspaces().Create(ctx, "no key")
	ws, _ := db.Workspaces().Create(ctx, "pro")
	db.Close()

	// the open release would turn Pro features off, so no key means no upgrade
	if _, _, err := proChannel(ctx); err == nil || !strings.Contains(err.Error(), "no workspace has a Budgie Cloud key") {
		t.Fatalf("no key: %v", err)
	}

	db, _ = sqlite.Open(ctx, filepath.Join(dir, "budgie.db"))
	admin, _ := db.Users().Create(ctx, ws, "ada@x.co", "Ada", "", "", "admin")
	st, _ := settings.Load(ctx, db)
	if err := st.Set(ctx, ws, admin.ID, map[string]json.RawMessage{"push.relay_key": json.RawMessage(`"bdg_ABCDEFGH"`)}); err != nil {
		t.Fatal(err)
	}
	w, _ := db.Workspaces().Get(ctx, ws)
	db.Close()
	base, h, err := proChannel(ctx)
	if err != nil || base != "https://cloud.example.com/v1/download/latest" ||
		h.Get("Authorization") != "Bearer bdg_ABCDEFGH" || h.Get("X-Relay-Secret") != w.RelaySecret || w.RelaySecret == "" {
		t.Fatalf("channel: %q %v %v", base, h, err)
	}
}

// the cloud gets the key on every file, and its refusals say what to fix
func TestUpgradeSendsTheKey(t *testing.T) {
	var got []string
	status := http.StatusOK
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	h := http.Header{}
	h.Set("Authorization", "Bearer bdg_X")
	r := release{base: srv.URL, client: srv.Client(), header: h}
	if _, err := r.get(context.Background(), "SHA256SUMS", 10); err != nil || len(got) != 1 || got[0] != "Bearer bdg_X" {
		t.Fatalf("header: %v %v", got, err)
	}
	status = http.StatusForbidden
	if _, err := r.get(context.Background(), "SHA256SUMS", 10); err == nil || !strings.Contains(err.Error(), "Pro plan") {
		t.Fatalf("403: %v", err)
	}
	status = http.StatusUnauthorized
	if _, err := r.get(context.Background(), "SHA256SUMS", 10); err == nil || !strings.Contains(err.Error(), "does not know") {
		t.Fatalf("401: %v", err)
	}

	// the secret never follows a redirect to another host
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect followed with %q", r.Header.Get("X-Relay-Secret"))
	}))
	t.Cleanup(other.Close)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, other.URL+"/x", http.StatusFound)
	})
	h.Set("X-Relay-Secret", "s")
	if _, err := r.get(context.Background(), "SHA256SUMS", 10); err == nil || !strings.Contains(err.Error(), "redirected") {
		t.Fatalf("redirect: %v", err)
	}
}

// a binary that dies on start (a failed migration) must not be reported as restarted
func TestRestartChecksTheServiceStaysUp(t *testing.T) {
	old, oldWait := systemctl, restartWait
	t.Cleanup(func() { systemctl, restartWait = old, oldWait })
	restartWait = 0
	var calls []string
	active := false
	systemctl = func(_ context.Context, _ io.Writer, args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "is-active" && !active {
			return errors.New("exit status 3")
		}
		return nil
	}
	var out strings.Builder
	if err := restart(context.Background(), &out); err == nil || strings.Contains(out.String(), "restarted") {
		t.Fatalf("dead service: err %v, out %q, calls %v", err, out.String(), calls)
	}
	active = true
	out.Reset()
	if err := restart(context.Background(), &out); err != nil || !strings.Contains(out.String(), "restarted") {
		t.Fatalf("live service: err %v, out %q", err, out.String())
	}
}
