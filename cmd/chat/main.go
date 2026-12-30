package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/acme/autocert"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/buildinfo"
	"github.com/budgiechat/budgiechat/internal/call"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/message"
	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/server"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/internal/user"
	"github.com/budgiechat/budgiechat/pro"
	"github.com/budgiechat/budgiechat/push"
	"github.com/budgiechat/budgiechat/store"
)

func main() {
	if len(os.Args) > 1 {
		if err := command(context.Background(), os.Stdin, os.Stdout, os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		slog.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

// command runs a one off job instead of the server.
//
//	chat reset-link <email>   prints a link that sets a new password, the way back for an admin who forgot theirs
//	chat credentials          reads a new password from stdin and prints what /api/setup takes for it (install.sh)
//	chat move-files s3|disk   moves every uploaded file to that storage; safe to stop and run again
//	chat upgrade              installs the newest signed release over this binary and restarts budgie (sudo)
//	chat version              prints the release this binary is
func command(ctx context.Context, in io.Reader, out io.Writer, args []string) error {
	switch {
	case len(args) == 1 && args[0] == "upgrade":
		return upgrade(ctx, out)
	case len(args) == 1 && args[0] == "version":
		// a release is its number; a dev build also says its commit
		v := version
		if rev := buildinfo.Revision(); v == "dev" && rev != "" {
			v += " " + rev
		}
		_, err := fmt.Fprintln(out, v)
		return err
	case len(args) == 2 && args[0] == "reset-link":
		return resetLink(ctx, out, args[1])
	case len(args) == 2 && args[0] == "move-files":
		return moveFiles(ctx, out, args[1])
	case len(args) == 1 && args[0] == "credentials":
		b, err := io.ReadAll(io.LimitReader(in, 1024))
		if err != nil {
			return err
		}
		password := strings.TrimRight(string(b), "\r\n")
		if msg := passwordProblem(password); msg != "" {
			return errors.New(msg)
		}
		c, code := user.Credentials(password)
		// the code goes to stderr, so the json on stdout stays the request body
		fmt.Fprintln(os.Stderr, code)
		return json.NewEncoder(out).Encode(c)
	}
	return errors.New("usage: chat reset-link <email>, chat credentials < password, chat move-files s3|disk, chat upgrade or chat version")
}

// startCalls opens the media port (CALL_PORT, "off" for no calls). The chat works
// without it, so a port that cannot be opened turns calls off and nothing else. It
// opens before the web server does, so a port that one needs must be left to it.
func startCalls(hub *realtime.Hub, db store.Store, listen []string) *call.Manager {
	port := env("CALL_PORT", "7882")
	if port == "off" {
		return nil
	}
	for _, addr := range listen {
		if _, p, err := net.SplitHostPort(addr); err == nil && p == port {
			slog.Warn("calls are off: CALL_PORT is the port of the web server", "port", port)
			return nil
		}
	}
	cfg := call.Config{UDPAddr: ":" + port, TCPAddr: ":" + port}
	if ips := env("CALL_PUBLIC_IP", ""); ips != "" {
		cfg.PublicIPs = strings.Split(ips, ",")
	}
	calls, err := call.New(cfg, call.Deps{Hub: hub,
		Access: func(ctx context.Context, ws, channel, user int64, write bool) (bool, error) {
			return hub.Access(ctx, ws, channel, user, write)
		},
		Members: db.Channels().MemberIDs})
	if err != nil {
		slog.Warn("calls are off", "err", err)
		return nil
	}
	slog.Info("calls are on", "port", port, "public_ip", cfg.PublicIPs)
	return calls
}

// envFile is where install.sh keeps the service's settings; tests swap it.
var envFile = "/etc/budgie.env"

// openData opens the server's database for a CLI command. The CLI does not get the
// service's EnvironmentFile, so with no DATA_DIR set it takes DATA_DIR, TLS_DOMAIN and
// PUSH_RELAY_URL from envFile. It never creates a database: a wrong folder would get an empty one.
func openData(ctx context.Context) (*sqlite.Store, string, error) {
	if os.Getenv("DATA_DIR") == "" {
		b, err := os.ReadFile(envFile)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, "", fmt.Errorf("%w; run it with sudo or set DATA_DIR", err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if ok && (k == "DATA_DIR" || k == "TLS_DOMAIN" || k == "PUSH_RELAY_URL") && os.Getenv(k) == "" {
				os.Setenv(k, strings.Trim(v, `"'`))
			}
		}
	}
	dir := env("DATA_DIR", "data")
	path := filepath.Join(dir, "budgie.db")
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, "", fmt.Errorf("no database at %s; set DATA_DIR to the server's data folder", path)
	} else if err != nil {
		return nil, "", fmt.Errorf("%w; run it with sudo", err)
	}
	db, err := sqlite.Open(ctx, path)
	return db, dir, err
}

func moveFiles(ctx context.Context, out io.Writer, to string) error {
	db, dataDir, err := openData(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	st, err := settings.Load(ctx, db)
	if err != nil {
		return err
	}
	stores := file.Stores{Disk: file.Disk{Dir: filepath.Join(dataDir, "files")}, Settings: st}
	ids, err := db.Workspaces().IDs(ctx)
	if err != nil {
		return err
	}
	for _, ws := range ids {
		n, err := file.Move(ctx, db, stores, ws, to, out)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "workspace %d: moved %d to %s\n", ws, n, to)
	}
	return nil
}

// passwordProblem is the web client's rule without its guess score, which needs
// word lists: so 12 characters at least.
func passwordProblem(p string) string {
	has := func(f func(rune) bool) bool { return strings.IndexFunc(p, f) >= 0 }
	if utf8.RuneCountInString(p) < 12 || !has(unicode.IsLetter) || !has(unicode.IsDigit) ||
		!has(func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		return "the password needs 12 characters or more, with a letter, a digit and a symbol"
	}
	return ""
}

func resetLink(ctx context.Context, out io.Writer, email string) error {
	db, _, err := openData(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	l, err := db.Users().Login(ctx, email)
	if err == nil && l.Deactivated {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no active account with the email %s", email)
	}
	if err != nil {
		return err
	}
	token, expires, err := user.NewResetLink(ctx, db, l.WorkspaceID, l.ID, 0)
	if err != nil {
		return err
	}
	link := "/reset/" + token
	if d := os.Getenv("TLS_DOMAIN"); d != "" {
		link = "https://" + d + link
	} else {
		link = "<your server's address>" + link
	}
	_, err = fmt.Fprintf(out, "%s\nIt works once, until %s.\n", link, expires.Format(time.RFC1123))
	return err
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// the database and the uploads live in one folder, so it is the whole backup
	dataDir := env("DATA_DIR", "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	var proMigrations fs.FS
	if p := pro.Get(); p != nil {
		proMigrations = p.Migrations()
	}
	db, err := sqlite.OpenPro(ctx, filepath.Join(dataDir, "budgie.db"), proMigrations)
	if err != nil {
		return err
	}
	defer db.Close()
	// background jobs end before the database closes: stop them, wait, then close
	var bg sync.WaitGroup
	defer bg.Wait()
	defer stop()
	// admin settings writes check the session again too, see auth.Guard
	st, err := settings.Load(ctx, auth.Guard(db))
	if err != nil {
		return err
	}
	a := auth.New(db, func(ws int64) int { return settings.Get[int](st, ws, "auth.session_idle_days") })
	bg.Go(func() { keep(ctx, "sessions", a.Run) })
	bg.Go(func() {
		repeat(ctx, 24*time.Hour, "prune changes", func(ctx context.Context) error {
			return message.PruneChanges(ctx, db, st)
		})
	})
	bg.Go(func() { repeat(ctx, 24*time.Hour, "optimize db", db.Optimize) })
	bg.Go(func() { repeat(ctx, 24*time.Hour, "old database copies", db.DropExpiredSnapshots) })
	bg.Go(func() { repeat(ctx, 2*time.Second, "wal checkpoint", db.Checkpoint) })
	disk := file.Disk{Dir: filepath.Join(dataDir, "files")}
	bg.Go(func() {
		repeat(ctx, time.Hour, "file cleanup", func(ctx context.Context) error {
			return file.Cleanup(ctx, db, file.Stores{Disk: disk, Settings: st})
		})
	})
	bg.Go(func() {
		repeat(ctx, 24*time.Hour, "storage reconcile", func(ctx context.Context) error {
			_, _, err := file.Reconcile(ctx, db, disk)
			return err
		})
	})

	sender, err := pushSender(ctx)
	if err != nil {
		return err
	}
	if _, relay := sender.(*push.Relay); relay {
		if err := warnNoRelayKey(ctx, db, st); err != nil {
			return err
		}
	}
	relayKey := func(ws int64) string { return settings.Get[string](st, ws, "push.relay_key") }
	hub := realtime.NewHub(a.Seen, func(ws int64) time.Duration {
		return time.Duration(settings.Get[int](st, ws, "notify.away_after_s")) * time.Second
	})
	worker := notify.NewWorker(db, time.Now,
		func(user int64) []notify.Device {
			var out []notify.Device
			for _, d := range hub.Devices(user) {
				out = append(out, notify.Device{Session: d.Session, Mobile: d.Mobile, Locked: d.Locked, Foreground: d.Foreground, Idle: d.Idle})
			}
			return out
		},
		func(ws int64, key string) int { return settings.Get[int](st, ws, key) },
		notify.Deliverer{Store: db, Sender: sender, RelayKey: relayKey}.Send)

	// pro.Get is nil unless this binary was built with the pro tag
	lic, err := license.Load(ctx, auth.Guard(db), pro.Get(), hub)
	if err != nil {
		return err
	}
	slog.Info("pro", "version", version, "built", lic.Built(), "revision", proRevision)

	if v := os.Getenv("TRUSTED_PROXIES"); v != "" {
		if httpx.TrustedProxies, err = httpx.ParseProxies(v); err != nil {
			return fmt.Errorf("TRUSTED_PROXIES: %w", err)
		}
	}

	setupCode := user.NewSetupCode()
	if done, err := db.Workspaces().Any(ctx); err != nil {
		return err
	} else if !done {
		// install.sh reads this line back
		slog.Info("not set up yet: open the site and enter the setup code", "setup_code", setupCode)
	}
	// TLS_DOMAIN set: https with Let's Encrypt; unset: plain http, fine at home
	domain, addr := env("TLS_DOMAIN", ""), ":8080"
	if domain != "" {
		addr = ":443"
	}
	listen := env("LISTEN_ADDR", addr)
	callsListen := []string{listen}
	if domain != "" {
		callsListen = append(callsListen, ":80")
	}
	calls := startCalls(hub, db, callsListen)
	srv := &http.Server{
		Addr: listen,
		Handler: server.New(server.Deps{Store: db, Settings: st, Auth: a, Hub: hub, Disk: disk, Push: sender,
			License: lic, SetupCode: setupCode, Worker: worker, Calls: calls}),
		ReadHeaderTimeout: 10 * time.Second,
		// go's default is 1 MB; real requests, webhooks too, send a few KB
		MaxHeaderBytes: 64 << 10,
		// a body that never comes must not hold the conn, also on routes that do not read
		// it. Uploads extend it with SetBodyDeadline; a websocket hijack clears it
		ReadTimeout: 30 * time.Second,
		IdleTimeout: 2 * time.Minute,
	}
	// after server.New, which gives it the reminders and the dnd modes
	bg.Go(func() { keep(ctx, "notify worker", worker.Run) })
	for name, job := range worker.Jobs {
		bg.Go(func() { keep(ctx, name, job) })
	}
	// Shutdown does not wait for hijacked websockets
	srv.RegisterOnShutdown(hub.CloseAll)
	errc := make(chan error, 2)
	if domain != "" {
		// gets the certificate on the first visit, renews it 30 days before it ends, keeps it in DATA_DIR/certs
		m := &autocert.Manager{Prompt: autocert.AcceptTOS, HostPolicy: autocert.HostWhitelist(domain),
			Cache: autocert.DirCache(filepath.Join(dataDir, "certs"))}
		srv.TLSConfig = m.TLSConfig()
		// :80 only answers the ACME challenge and redirects to https
		redirect := &http.Server{Addr: ":80", Handler: m.HTTPHandler(nil),
			ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
		srv.RegisterOnShutdown(func() { redirect.Close() })
		go func() { errc <- redirect.ListenAndServe() }()
		go func() { errc <- srv.ListenAndServeTLS("", "") }()
	} else {
		go func() { errc <- srv.ListenAndServe() }()
	}
	slog.Info("listening", "addr", srv.Addr, "tls_domain", domain)
	if plainHTTPWarning(listen, domain, os.Getenv("TRUSTED_PROXIES")) {
		slog.Warn("plain http on a non-loopback address: passwords and session cookies go unencrypted; set TLS_DOMAIN or put a TLS proxy in front and set TRUSTED_PROXIES", "addr", listen)
	}
	// profiles on their own port, only when PPROF_ADDR is set and is a loopback address
	if addr := env("PPROF_ADDR", ""); addr != "" && !loopback(addr) {
		slog.Warn("pprof not started, PPROF_ADDR must be a loopback address like 127.0.0.1:6060", "addr", addr)
	} else if addr != "" {
		mux := http.NewServeMux()
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		// Index knows only the runtime profiles; cpu and trace need their own handlers
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
		go func() { slog.Warn("pprof stopped", "err", http.ListenAndServe(addr, mux)) }()
		slog.Info("pprof listening", "addr", addr)
	}

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// before the sockets close, so that people in a call are told
	if calls != nil {
		calls.Close()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// pushSender picks the push sender by PUSH_MODE: log (default), direct with this
// server's own APNs and FCM keys, or relay through the Budgie push relay.
func pushSender(ctx context.Context) (push.Sender, error) {
	switch mode := env("PUSH_MODE", "log"); mode {
	case "log":
		return push.Log{}, nil
	case "direct":
		return push.DirectFromEnv(ctx)
	case "relay":
		// each workspace has its own key in the settings and its own secret in the database
		return push.NewRelay(os.Getenv("PUSH_RELAY_URL"))
	default:
		return nil, fmt.Errorf("PUSH_MODE %q is not supported", mode)
	}
}

// warnNoRelayKey says at start which workspaces will not send pushes.
func warnNoRelayKey(ctx context.Context, db store.Store, st *settings.Store) error {
	ids, err := db.Workspaces().IDs(ctx)
	if err != nil {
		return err
	}
	for _, ws := range ids {
		if settings.Get[string](st, ws, "push.relay_key") == "" {
			slog.Warn("PUSH_MODE=relay with no relay key, this workspace sends no pushes: add the key from Budgie Cloud in the admin settings", "workspace", ws)
		}
	}
	return nil
}

// repeat runs job now and then every d until ctx ends. Errors are logged.
// guarded turns a panic in f into an error: one bad row must not end the process.
func guarded(f func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	return f()
}

// keep runs a background loop again a minute after it panics, until ctx ends.
func keep(ctx context.Context, name string, run func(context.Context)) {
	for ctx.Err() == nil {
		if err := guarded(func() error { run(ctx); return nil }); err != nil {
			slog.Error("background job panicked", "job", name, "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(time.Minute):
			}
		}
	}
}

func repeat(ctx context.Context, d time.Duration, name string, job func(context.Context) error) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		if err := guarded(func() error { return job(ctx) }); err != nil && ctx.Err() == nil {
			slog.Warn("job failed", "job", name, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// plainHTTPWarning says the server takes plain http from other machines:
// no TLS of its own and no proxy in front that would do it.
func plainHTTPWarning(listen, domain, proxies string) bool {
	if domain != "" || proxies != "" {
		return false
	}
	host, _, _ := net.SplitHostPort(listen)
	return !loopback(listen) && host != "localhost"
}

// loopback tells if addr is reachable only from this machine; ":6060" listens on every interface
func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
