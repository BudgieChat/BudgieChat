package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/budgiechat/budgiechat/internal/releasekey"
	"github.com/budgiechat/budgiechat/internal/settings"
)

// version is the release this binary is, which make release sets
var version = "dev"

// releaseKey checks both signatures on SHA256SUMS; cmd/release-sign makes it.
// Its seed is kept offline by the maintainer.
var releaseKey = mustReleaseKey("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")

const releaseURL = "https://github.com/budgiechat/budgiechat/releases/latest/download"

func mustReleaseKey(s string) releasekey.Key {
	k, err := releasekey.ParseKey(s)
	if err != nil {
		panic("bad release public key")
	}
	return k
}

// upgrade puts the newest release in place of this binary and restarts the service.
// A Pro build takes its release from Budgie Cloud, the open one from GitHub.
func upgrade(ctx context.Context, out io.Writer) error {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return err
	}
	name, err := binaryName(runtime.GOOS, runtime.GOARCH, goarm())
	if err != nil {
		return err
	}
	r := release{
		base:   env("BUDGIE_URL", releaseURL),
		key:    releaseKey,
		client: &http.Client{Timeout: 10 * time.Minute, CheckRedirect: httpsOnly},
	}
	// the open release has no Pro module: Pro features would be gone
	if proRevision != "" && os.Getenv("BUDGIE_URL") == "" {
		if r.base, r.header, err = proChannel(ctx); err != nil {
			return err
		}
	}
	next, err := r.install(ctx, exe, name, version)
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("%w; run it with sudo", err)
	}
	if err != nil {
		return err
	}
	if next == "" {
		fmt.Fprintf(out, "budgie %s is the newest release\n", version)
		return nil
	}
	fmt.Fprintf(out, "installed budgie %s, the old binary is %s.prev\n", next, exe)
	if _, err := os.Stat("/etc/systemd/system/budgie.service"); err != nil {
		fmt.Fprintln(out, "restart the server to run it")
		return nil
	}
	return restart(ctx, out)
}

// systemctl runs systemctl with out as its output; tests swap it.
var systemctl = func(ctx context.Context, out io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

// restartWait is how long a restarted server gets to die on start, like in a failed migration.
var restartWait = 3 * time.Second

func restart(ctx context.Context, out io.Writer) error {
	if err := systemctl(ctx, out, "restart", "budgie"); err != nil {
		return fmt.Errorf("systemctl restart budgie: %w", err)
	}
	// a binary that dies on start leaves the unit failed or restarting, not active
	select {
	case <-time.After(restartWait):
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := systemctl(ctx, io.Discard, "is-active", "--quiet", "budgie"); err != nil {
		return errors.New("budgie did not stay up after the restart; see journalctl -u budgie, the old binary is next to it as .prev")
	}
	fmt.Fprintln(out, "restarted")
	return nil
}

type release struct {
	base   string // the folder with SHA256SUMS, its .sig and the binaries
	key    releasekey.Key
	client *http.Client
	header http.Header // the workspace's key and secret for Budgie Cloud, none for GitHub
}

// proChannel is Budgie Cloud's latest Pro release, with the first workspace that
// has a relay key: the cloud gives the Pro binary only to a Pro plan's key.
func proChannel(ctx context.Context) (string, http.Header, error) {
	db, _, err := openData(ctx)
	if err != nil {
		return "", nil, err
	}
	defer db.Close()
	st, err := settings.Load(ctx, db)
	if err != nil {
		return "", nil, err
	}
	ids, err := db.Workspaces().IDs(ctx)
	if err != nil {
		return "", nil, err
	}
	for _, id := range ids {
		key := settings.Get[string](st, id, "push.relay_key")
		if key == "" {
			continue
		}
		w, err := db.Workspaces().Get(ctx, id)
		if err != nil {
			return "", nil, err
		}
		h := http.Header{}
		h.Set("Authorization", "Bearer "+key)
		h.Set("X-Relay-Secret", w.RelaySecret)
		base := strings.TrimSuffix(env("PUSH_RELAY_URL", "https://budgiechat.com"), "/")
		return base + "/v1/download/latest", h, nil
	}
	return "", nil, errors.New("this is a Pro build and no workspace has a Budgie Cloud key; " +
		"add it in the admin panel's push settings, or set BUDGIE_URL to the folder of your Pro release")
}

// install replaces exe with the release's binary called name. It returns the new
// version, or "" when the release is not newer than current.
func (r release) install(ctx context.Context, exe, name, current string) (string, error) {
	if !strings.HasPrefix(r.base, "https://") {
		return "", fmt.Errorf("%s is not https", r.base)
	}
	sums, err := r.get(ctx, "SHA256SUMS", 1<<20)
	if err != nil {
		return "", err
	}
	sig, err := r.get(ctx, "SHA256SUMS.sig", 1<<13)
	if err != nil {
		return "", err
	}
	if r.key.Verify(sums, sig) != nil {
		return "", errors.New("SHA256SUMS is not signed by Budgie; nothing was installed")
	}
	next, hashes, err := parseSums(sums)
	if err != nil {
		return "", err
	}
	// a dev build takes any release; otherwise a signed but older release with known bugs is refused
	if current != "dev" {
		cur, ok := parseVersion(current)
		if !ok {
			return "", fmt.Errorf("this binary's version %q cannot be compared", current)
		}
		switch nv, _ := parseVersion(next); cmpVersion(nv, cur) {
		case 0:
			return "", nil
		case -1:
			return "", fmt.Errorf("the release (%s) is older than this binary (%s)", next, current)
		}
	}
	want, ok := hashes[name]
	if !ok {
		return "", fmt.Errorf("the release has no %s", name)
	}

	resp, err := r.open(ctx, name)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	// in exe's folder so the rename below stays on one filesystem
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".budgie-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // a no-op after the rename
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, 512<<20))
	// on disk before the rename: a power cut must not leave an empty binary
	if err == nil {
		err = tmp.Sync()
	}
	if err2 := tmp.Close(); err == nil {
		err = err2
	}
	if err != nil {
		return "", err
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return "", fmt.Errorf("%s does not match SHA256SUMS; nothing was installed", name)
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return "", err
	}
	// best effort: a filesystem without hard links just has no .prev
	os.Remove(exe + ".prev")
	_ = os.Link(exe, exe+".prev")
	// rename swaps it in one step, the running server keeps its old file
	if err := os.Rename(tmp.Name(), exe); err != nil {
		return "", err
	}
	return next, nil
}

func (r release) open(ctx context.Context, name string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(r.base, "/")+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	client := r.client
	if r.header != nil {
		// a redirect would carry the secret to another host: the cloud serves files itself
		c := *r.client
		c.CheckRedirect = func(*http.Request, []*http.Request) error {
			return errors.New("Budgie Cloud redirected a download; nothing was installed")
		}
		client = &c
		for k, v := range r.header {
			req.Header[k] = v
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		switch {
		case r.header != nil && resp.StatusCode == http.StatusUnauthorized:
			return nil, fmt.Errorf("download %s: Budgie Cloud does not know this workspace's key", name)
		case r.header != nil && resp.StatusCode == http.StatusForbidden:
			return nil, fmt.Errorf("download %s: the Pro binary needs a Pro plan, and the key must belong to this server", name)
		}
		return nil, fmt.Errorf("download %s: %s", name, resp.Status)
	}
	return resp, nil
}

func (r release) get(ctx context.Context, name string, max int64) ([]byte, error) {
	resp, err := r.open(ctx, name)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err == nil && int64(len(b)) > max {
		err = fmt.Errorf("%s is too big", name)
	}
	return b, err
}

// httpsOnly keeps a redirect from taking a download to plain http
func httpsOnly(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("redirect to %s is not https", req.URL)
	}
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	return nil
}

// parseSums reads SHA256SUMS: a "version 1.2.3" line, then shasum's "<hash>  <name>" lines.
func parseSums(b []byte) (string, map[string]string, error) {
	var next string
	hashes := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if v, ok := strings.CutPrefix(line, "version "); ok {
			next = v
			continue
		}
		if hash, name, ok := strings.Cut(line, "  "); ok {
			hashes[name] = hash
		}
	}
	if _, ok := parseVersion(next); !ok {
		return "", nil, fmt.Errorf("SHA256SUMS has no version line")
	}
	return next, hashes, nil
}

func parseVersion(s string) ([3]int, bool) {
	var v [3]int
	parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func cmpVersion(a, b [3]int) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// binaryName is the release file this machine runs, the names make release writes
func binaryName(goos, goarch, arm string) (string, error) {
	if goos == "linux" {
		switch goarch {
		case "amd64", "arm64":
			return "budgie-linux-" + goarch, nil
		case "arm":
			if arm == "6" || arm == "7" {
				return "budgie-linux-armv" + arm, nil
			}
		}
	}
	return "", fmt.Errorf("no release for %s/%s", goos, goarch)
}

// goarm is the GOARM this binary was built with, like "7"
func goarm() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "GOARM" {
				return s.Value[:1]
			}
		}
	}
	return ""
}
