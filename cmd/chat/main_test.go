package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/internal/testdb"
)

func TestLoopback(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:6060":     true,
		"[::1]:6060":         true,
		"localhost:6060":     false, // a name hangs on /etc/hosts; only an ip says loopback
		":6060":              false, // every interface
		"0.0.0.0:6060":       false,
		"192.168.1.124:6060": false,
		"127.0.0.1":          false, // no port, SplitHostPort fails
	} {
		if got := loopback(addr); got != want {
			t.Errorf("loopback(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestGuarded(t *testing.T) {
	if err := guarded(func() error { panic("bad row") }); err == nil || !strings.Contains(err.Error(), "bad row") {
		t.Fatalf("panic: %v", err)
	}
	if err := guarded(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestResetLink(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("TLS_DOMAIN", "chat.example.com")
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(dir, "budgie.db"))
	if err != nil {
		t.Fatal(err)
	}
	ws, _ := db.Workspaces().Create(ctx, "w")
	if _, err := db.Users().Create(ctx, ws, "ada@x.co", "Ada", "", "", "admin"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	var out bytes.Buffer
	if err := command(ctx, nil, &out, []string{"reset-link", "ADA@x.co"}); err != nil || !strings.HasPrefix(out.String(), "https://chat.example.com/reset/") {
		t.Fatalf("link: %v %q", err, out.String())
	}
	if err := command(ctx, nil, &out, []string{"reset-link", "nobody@x.co"}); err == nil || !strings.Contains(err.Error(), "no active account") {
		t.Fatalf("unknown email: %v", err)
	}
	if err := command(ctx, nil, &out, []string{"reset-link"}); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("usage: %v", err)
	}
}

// sudo budgie reset-link has no service env: it reads /etc/budgie.env and never makes a new db
func TestCLIReadsEnvFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", "")
	t.Setenv("TLS_DOMAIN", "")
	envFile = filepath.Join(t.TempDir(), "budgie.env")
	t.Cleanup(func() { envFile = "/etc/budgie.env" })
	os.WriteFile(envFile, []byte("LISTEN_ADDR=:443\nDATA_DIR="+dir+"\nTLS_DOMAIN=chat.example.com\n"), 0o600)
	ctx := context.Background()
	var out bytes.Buffer
	if err := command(ctx, nil, &out, []string{"reset-link", "ada@x.co"}); err == nil || !strings.Contains(err.Error(), "no database at "+dir) {
		t.Fatalf("missing db: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "budgie.db")); err == nil {
		t.Fatal("the cli created a database")
	}
	db, err := sqlite.Open(ctx, filepath.Join(dir, "budgie.db"))
	if err != nil {
		t.Fatal(err)
	}
	ws, _ := db.Workspaces().Create(ctx, "w")
	db.Users().Create(ctx, ws, "ada@x.co", "Ada", "", "", "admin")
	db.Close()
	t.Setenv("DATA_DIR", "")
	t.Setenv("TLS_DOMAIN", "")
	if err := command(ctx, nil, &out, []string{"reset-link", "ada@x.co"}); err != nil || !strings.HasPrefix(out.String(), "https://chat.example.com/reset/") {
		t.Fatalf("link: %v %q", err, out.String())
	}
}

func TestCredentialsCommand(t *testing.T) {
	var out bytes.Buffer
	if err := command(context.Background(), strings.NewReader("weak1!\n"), &out, []string{"credentials"}); err == nil {
		t.Fatal("weak password passed")
	}
	if err := command(context.Background(), strings.NewReader("correct horse 7!\n"), &out, []string{"credentials"}); err != nil {
		t.Fatal(err)
	}
	var c struct {
		AuthKey string `json:"auth_key"`
		Key     struct{ Locked string }
	}
	if err := json.Unmarshal(out.Bytes(), &c); err != nil || c.AuthKey == "" || c.Key.Locked == "" {
		t.Fatalf("output %q: %v", out.String(), err)
	}
}

func TestRelayModeWithoutAKeyWarns(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	st, err := settings.Load(ctx, auth.Guard(db))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	if err := warnNoRelayKey(ctx, db, st); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "no relay key") {
		t.Fatalf("log: %s", buf.String())
	}
	buf.Reset()
	const key = "bdg_ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if err := st.Set(ctx, ws, admin, map[string]json.RawMessage{"push.relay_key": json.RawMessage(`"` + key + `"`)}); err != nil {
		t.Fatal(err)
	}
	if err := warnNoRelayKey(ctx, db, st); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("log with a key: %s", buf.String())
	}
}
