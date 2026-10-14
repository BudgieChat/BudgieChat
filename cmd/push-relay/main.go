// Command push-relay sends pushes for self-hosted servers with Budgie's own APNs and FCM keys.
// RELAY_KEYS lists the servers as key=pushes_per_day,key2=pushes_per_day.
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

	quotas, err := parseKeys(os.Getenv("RELAY_KEYS"))
	if err != nil {
		return err
	}
	sender, err := push.DirectFromEnv(ctx)
	if err != nil {
		return err
	}
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8081"
	}
	srv := &http.Server{Addr: addr, Handler: &push.RelayServer{Sender: sender, Quotas: quotas, Now: time.Now}, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("relay listening", "addr", addr, "keys", len(quotas))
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
			return nil, fmt.Errorf("RELAY_KEYS: %q is not key=pushes_per_day", part)
		}
		quotas[key] = quota
	}
	if len(quotas) == 0 {
		return nil, errors.New("RELAY_KEYS is empty")
	}
	return quotas, nil
}
