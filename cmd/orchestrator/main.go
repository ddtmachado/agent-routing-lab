package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/orchestrator"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("startup or server failure", "error", err)
		os.Exit(1)
	}
}

func run() error {
	path := flag.String("config", "configs/offline.yaml", "startup YAML configuration")
	flag.Parse()
	c, err := config.Load(*path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	registry, err := delegation.New(ctx, c)
	if err != nil {
		return err
	}
	defer func() {
		if err := registry.Close(); err != nil {
			slog.Error("client cleanup failed", "error", err)
		}
	}()
	p := routing.NewPolicy(c)
	classifier, err := routing.New(c, p)
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: c.Server.Listen, Handler: orchestrator.New(c, classifier, registry).Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: c.Server.Timeout, WriteTimeout: c.Server.Timeout + time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	done := make(chan error, 1)
	go func() {
		if c.Server.TLSCert != "" {
			done <- srv.ListenAndServeTLS(c.Server.TLSCert, c.Server.TLSKey)
		} else {
			done <- srv.ListenAndServe()
		}
	}()
	slog.Info("orchestrator started", "listen", c.Server.Listen, "backend", c.Routing.Backend)
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), c.Server.Timeout+time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}
