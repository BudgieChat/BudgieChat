package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/message"
	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/push"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/server"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// the database and the uploads live in one folder, so it is the whole backup
	dataDir := env("DATA_DIR", "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	db, err := sqlite.Open(ctx, filepath.Join(dataDir, "budgie.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	defer stop() // background jobs end before the database closes
	st, err := settings.Load(ctx, db)
	if err != nil {
		return err
	}
	a := auth.New(db, func(ws int64) int { return settings.Get[int](st, ws, "auth.session_idle_days") })
	go a.Run(ctx)
	go repeat(ctx, 24*time.Hour, "prune changes", func(ctx context.Context) error {
		return message.PruneChanges(ctx, db, st)
	})
	go repeat(ctx, 24*time.Hour, "optimize db", db.Optimize)
	disk := file.Disk{Dir: filepath.Join(dataDir, "files")}
	go repeat(ctx, time.Hour, "file cleanup", func(ctx context.Context) error {
		return file.Cleanup(ctx, db, disk)
	})
	go repeat(ctx, 24*time.Hour, "storage reconcile", func(ctx context.Context) error {
		_, _, err := file.Reconcile(ctx, db, disk)
		return err
	})

	sender, err := pushSender(ctx)
	if err != nil {
		return err
	}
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
		notify.Deliverer{Store: db, Sender: sender, Content: func(ws int64) string { return settings.Get[string](st, ws, "push.content") }}.Send)
	go worker.Run(ctx)

	srv := &http.Server{
		Addr:              env("LISTEN_ADDR", ":8080"),
		Handler:           server.New(server.Deps{Store: db, Settings: st, Auth: a, Hub: hub, Disk: disk, Push: sender}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	// Shutdown does not wait for hijacked websockets
	srv.RegisterOnShutdown(hub.CloseAll)
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", srv.Addr)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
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
		url, key := os.Getenv("PUSH_RELAY_URL"), os.Getenv("PUSH_RELAY_KEY")
		if url == "" || key == "" {
			return nil, errors.New("PUSH_MODE=relay needs PUSH_RELAY_URL and PUSH_RELAY_KEY")
		}
		return push.Relay{URL: url, Key: key, Client: &http.Client{Timeout: 10 * time.Second}}, nil
	default:
		return nil, fmt.Errorf("PUSH_MODE %q is not supported", mode)
	}
}

// repeat runs job now and then every d until ctx ends. Errors are logged.
func repeat(ctx context.Context, d time.Duration, name string, job func(context.Context) error) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		if err := job(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("job failed", "job", name, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
