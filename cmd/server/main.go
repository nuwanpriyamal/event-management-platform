// Command server runs the HTTP API.
//
//	server              migrate, then serve
//	server migrate      migrate and exit
//	server healthcheck  exit 0 if the local server answers /healthz (for Docker)
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nuwanpriyamal/event-management-platform/internal/agent"
	"github.com/nuwanpriyamal/event-management-platform/internal/app"
	"github.com/nuwanpriyamal/event-management-platform/internal/authn"
	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/copilot"
	"github.com/nuwanpriyamal/event-management-platform/internal/db"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func run() error {
	addr := env("ADDR", ":8080")
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		resp, err := http.Get("http://127.0.0.1" + addr + "/healthz")
		if err != nil || resp.StatusCode != http.StatusNoContent {
			os.Exit(1)
		}
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	database, err := db.Open(ctx, env("DATABASE_URL", "postgres://postgres:postgres@localhost:55432/events?sslmode=disable"))
	if err != nil {
		return err
	}
	defer database.Close()
	if err := db.Migrate(database); err != nil {
		return err
	}
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		slog.Info("migrations applied")
		return nil
	}

	policy, err := authz.NewPolicy(ctx, database)
	if err != nil {
		return err
	}
	go func() { // pick up role/permission changes without a restart
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := policy.Reload(ctx); err != nil {
					slog.Warn("policy reload", "err", err)
				}
			}
		}
	}()
	go app.DispatchOutbox(ctx, database, app.LogMailer{}, 2*time.Second)

	a := &app.App{
		DB:     database,
		Auth:   authn.NewKratos(env("KRATOS_PUBLIC_URL", "http://localhost:4433"), database),
		Policy: policy,
		Copilot: copilot.NewManager(database, env("AGENT_API_URL", "http://localhost"+addr), func(string) agent.Model {
			if key := os.Getenv("LLM_API_KEY"); key != "" {
				return agent.NewMessagesModel(os.Getenv("LLM_BASE_URL"), key, env("LLM_MODEL", ""))
			}
			return copilot.OfflinePlanner{}
		}),
	}
	srv := &http.Server{Addr: addr, Handler: a.Router(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	slog.Info("listening", "addr", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
