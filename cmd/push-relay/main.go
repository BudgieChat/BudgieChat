// Command push-relay sends pushes for self-hosted servers with Budgie's own APNs and FCM keys.
// No keys are handed out: a workspace's uid comes from its own secret, so only its
// server can push in its name. RELAY_DAILY is the pushes a workspace sends a day
// (1000 if unset); RELAY_QUOTAS gives some uids their own, as
// uid=pushes_per_day,uid2=pushes_per_day. TRUSTED_PROXIES as in the chat server.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/push"
)

func main() {
	if err := run(); err != nil {
		slog.Error("relay stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	quotas := map[string]int{}
	if v := os.Getenv("RELAY_QUOTAS"); v != "" {
		var err error
		if quotas, err = parseKeys(v); err != nil {
			return fmt.Errorf("RELAY_QUOTAS: %w", err)
		}
	}
	daily := 1000
	if v := os.Getenv("RELAY_DAILY"); v != "" {
		var err error
		if daily, err = strconv.Atoi(v); err != nil || daily < 0 {
			return fmt.Errorf("RELAY_DAILY: %q is not a number of pushes", v)
		}
	}
	if v := os.Getenv("TRUSTED_PROXIES"); v != "" {
		var err error
		if httpx.TrustedProxies, err = httpx.ParseProxies(v); err != nil {
			return fmt.Errorf("TRUSTED_PROXIES: %w", err)
		}
	}
	sender, err := push.DirectFromEnv(ctx)
	if err != nil {
		return err
	}
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8081"
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           &push.RelayServer{Sender: sender, Daily: daily, Quotas: quotas, Now: time.Now},
		ReadHeaderTimeout: 10 * time.Second,
		// a body that never comes must not hold a conn forever, before any key check; bodies are 64 KB at most
		ReadTimeout: 15 * time.Second,
		// the APNs and FCM clients give up after 10 seconds, so the answer never takes longer
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("relay listening", "addr", addr, "daily", daily, "own_quotas", len(quotas))
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func parseKeys(s string) (map[string]int, error) {
	quotas := map[string]int{}
	for _, part := range strings.Split(s, ",") {
		key, n, ok := strings.Cut(strings.TrimSpace(part), "=")
		quota, err := strconv.Atoi(n)
		if !ok || key == "" || err != nil || quota < 0 {
			return nil, fmt.Errorf("%q is not uid=pushes_per_day", part)
		}
		quotas[key] = quota
	}
	if len(quotas) == 0 {
		return nil, errors.New("no uid=pushes_per_day in it")
	}
	return quotas, nil
}
