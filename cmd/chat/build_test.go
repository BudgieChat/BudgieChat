package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// when the plain http warning is written.
func TestPlainHTTPWarning(t *testing.T) {
	for _, tt := range []struct {
		listen, domain, proxies string
		want                    bool
	}{
		{":8080", "", "", true}, // the default
		{"0.0.0.0:8080", "", "", true},
		{"[::]:8080", "", "", true},
		{"192.168.1.20:8080", "", "", true},
		{"10.0.0.5:80", "", "", true},
		{"example.com:8080", "", "", true},
		{"8080", "", "", true}, // not even an address: the server will not start, the warning is harmless
		{"", "", "", true},
		{"127.0.0.1:8080", "", "", false},
		{"127.0.0.2:8080", "", "", false},
		{"[::1]:8080", "", "", false},
		{"localhost:8080", "", "", false},
		{":443", "chat.example.com", "", false},
		{":8080", "chat.example.com", "", false},
		{":8080", "", "172.16.0.0/12", false}, // with a proxy configured
		{":8080", "", "10.0.0.1", false},
		{"0.0.0.0:8080", "chat.example.com", "10.0.0.1", false},
		{"[::ffff:127.0.0.1]:8080", "", "", false},
		{"localhost.evil.com:8080", "", "", true},
		{"127.0.0.1.evil.com:8080", "", "", true},
	} {
		if got := plainHTTPWarning(tt.listen, tt.domain, tt.proxies); got != tt.want {
			t.Errorf("listen=%q domain=%q proxies=%q: %v, want %v", tt.listen, tt.domain, tt.proxies, got, tt.want)
		}
	}
}


func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=q@q", "-c", "user.name=q", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func makeIn(dir string, args ...string) (string, error) {
	cmd := exec.Command("make", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// `make committed` and the fresh go.work, in a throw away pair of repos.
func TestMakeCommittedAndGoWork(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("no make")
	}
	mk, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	be := filepath.Join(t.TempDir(), "chat-backend")
	os.MkdirAll(be, 0o755)
	git(t, be, "init", "-q")
	os.MkdirAll(filepath.Join(be, "internal/webui/dist"), 0o755)
	os.WriteFile(filepath.Join(be, "Makefile"), mk, 0o644)
	os.WriteFile(filepath.Join(be, "a.go"), []byte("package a\n"), 0o644)
	os.WriteFile(filepath.Join(be, "internal/webui/dist/index.html"), []byte("old"), 0o644)
	os.MkdirAll(filepath.Join(be, "web/src"), 0o755)
	os.WriteFile(filepath.Join(be, "web/src/app.ts"), []byte("x"), 0o644)
	git(t, be, "add", ".")
	git(t, be, "commit", "-qm", "init")

	ok := func(what string) {
		t.Helper()
		if out, err := makeIn(be, "committed"); err != nil {
			t.Fatalf("%s: make committed failed: %v %s", what, err, out)
		}
	}
	fails := func(what, msg string) {
		t.Helper()
		out, err := makeIn(be, "committed")
		if err == nil || !strings.Contains(out, msg) {
			t.Fatalf("%s: want failure with %q, got %v %s", what, msg, err, out)
		}
	}
	ok("clean")
	os.MkdirAll(filepath.Join(be, ".claude"), 0o755)
	os.WriteFile(filepath.Join(be, ".claude/x"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(be, "web/scratch.txt"), []byte("x"), 0o644)
	ok("untracked files")
	os.WriteFile(filepath.Join(be, "internal/webui/dist/index.html"), []byte("rebuilt by make web"), 0o644)
	ok("the web build written in")
	os.WriteFile(filepath.Join(be, "a.go"), []byte("package a // changed\n"), 0o644)
	fails("tracked change in chat-backend", "chat-backend has uncommitted changes")
	git(t, be, "checkout", "a.go")
	ok("reverted")
	os.WriteFile(filepath.Join(be, "web/src/app.ts"), []byte("changed"), 0o644)
	fails("tracked change in web", "chat-backend has uncommitted changes")
	git(t, be, "checkout", "web/src/app.ts")
	// staged only
	os.WriteFile(filepath.Join(be, "a.go"), []byte("package a // staged\n"), 0o644)
	git(t, be, "add", "a.go")
	fails("staged change", "chat-backend has uncommitted changes")
	git(t, be, "reset", "-q", "--hard")
	// a deleted tracked file
	os.Remove(filepath.Join(be, "a.go"))
	fails("deleted file", "chat-backend has uncommitted changes")
	git(t, be, "checkout", "a.go")

	// release asks for the check first and writes go.work every time
	out, err := makeIn(be, "-n", "release", "VERSION=1.2.3", "RELEASE_KEY=x")
	if err != nil {
		t.Fatalf("dry run: %v %s", err, out)
	}
	iCheck, iWeb, iWork := strings.Index(out, "has uncommitted changes"), strings.Index(out, "npm ci"), strings.Index(out, "> go.work")
	if iCheck < 0 || iWeb < 0 || iWork < 0 || !(iCheck < iWeb) {
		t.Fatalf("release order: committed %d, web %d, go.work %d\n%s", iCheck, iWeb, iWork, out)
	}
	// with a go.work already there it is still written
	os.WriteFile(filepath.Join(be, "go.work"), []byte("STALE\n"), 0o644)
	if out, err := makeIn(be, "go.work"); err != nil {
		t.Fatalf("go.work: %v %s", err, out)
	}
	b, _ := os.ReadFile(filepath.Join(be, "go.work"))
	if strings.Contains(string(b), "STALE") || !strings.Contains(string(b), "../budgie-cloud") || !strings.Contains(string(b), "toolchain") {
		t.Fatalf("go.work: %q", b)
	}
	// a go.work that is not tracked does not stop the next release
	ok("go.work untracked")
}
