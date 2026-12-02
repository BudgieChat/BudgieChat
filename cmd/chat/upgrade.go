package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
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
)

// version is the release this binary is, which make release sets
var version = "dev"

// releaseKey checks the signature on SHA256SUMS; cmd/release-sign makes it.
// A development key until the production one is made offline.
var releaseKey = mustReleaseKey("hheTXjlpQGImTlAly/puvu3HGhh5ybhFrOgvQBS2AEk=")

const releaseURL = "https://github.com/budgiechat/budgiechat/releases/latest/download"

func mustReleaseKey(s string) ed25519.PublicKey {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		panic("bad release public key")
	}
	return b
}

// upgrade puts the newest release in place of this binary and restarts the service.
// ponytail: open binaries only; the pro channel comes with budgie-cloud's /v1/download and the bdg_ key
func upgrade(ctx context.Context, out io.Writer) error {
	// the open release has no Pro module: Pro features would be gone
	if proRevision != "" && os.Getenv("BUDGIE_URL") == "" {
		return errors.New("this is a Pro build and the public release is the open one; " +
			"set BUDGIE_URL to the folder of your Pro release, or ask Budgie for the new binary")
	}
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
	key    ed25519.PublicKey
	client *http.Client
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
	sig, err := r.get(ctx, "SHA256SUMS.sig", 1<<10)
	if err != nil {
		return "", err
	}
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || !ed25519.Verify(r.key, sums, s) {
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
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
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
