package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/orchestrator"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
	"github.com/ddtmachado/agent-routing-lab/internal/routing/azure"
	"github.com/ddtmachado/agent-routing-lab/internal/routing/mock"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow/adk"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow/maf"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow/purego"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func main() {
	log.Logger = zerolog.New(os.Stdout).Level(zerolog.InfoLevel).With().Timestamp().Logger()

	if err := run(); err != nil {
		log.Error().Err(err).Msg("startup or server failure")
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	registry, err := delegation.New(ctx, c)
	if err != nil {
		return err
	}

	defer func() {
		if err := registry.Close(); err != nil {
			log.Error().Err(err).Msg("client cleanup failed")
		}
	}()

	p := routing.NewPolicy(c)

	classifier, err := newClassifier(c, p)
	if err != nil {
		return err
	}

	engine, err := newRunner(c.Orchestration.Runtime, workflow.Steps{Classifier: classifier, Policy: p, Dispatcher: registry, Timeout: c.Routing.Timeout, Runtime: c.Orchestration.Runtime})
	if err != nil {
		return err
	}

	srv := &http.Server{Addr: c.Server.Listen, Handler: orchestrator.New(c, engine).Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: c.Server.Timeout, WriteTimeout: c.Server.Timeout + time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	done := make(chan error, 1)

	go func() {
		if c.Server.TLSCert != "" {
			done <- srv.ListenAndServeTLS(c.Server.TLSCert, c.Server.TLSKey)
		} else {
			done <- srv.ListenAndServe()
		}
	}()

	log.Info().Str("listen", c.Server.Listen).Str("runtime", c.Orchestration.Runtime).Str("backend", c.Routing.Backend).Msg("orchestrator started")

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

func newClassifier(c config.Config, p routing.Policy) (routing.Classifier, error) { //nolint:ireturn // Explicit startup selection of the classifier implementation.
	switch c.Routing.Backend {
	case "mock":
		return mock.Classifier{Criteria: p.Criteria}, nil
	case "azure":
		return azure.New(c, p)
	default:
		return nil, fmt.Errorf("unsupported classifier %q", c.Routing.Backend)
	}
}

func newRunner(runtime string, steps workflow.Steps) (orchestrator.Runner, error) { //nolint:ireturn // Explicit startup selection of the workflow implementation.
	switch runtime {
	case "go":
		return purego.Runner{Steps: steps}, nil
	case "adk":
		return adk.Runner{Steps: steps}, nil
	case "maf":
		return maf.Runner{Steps: steps}, nil
	default:
		return nil, fmt.Errorf("unsupported runtime %q", runtime)
	}
}
