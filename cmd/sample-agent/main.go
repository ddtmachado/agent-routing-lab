package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	a2agrpc "github.com/a2aproject/a2a-go/v2/a2agrpc/v1"
	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/demo"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

func main() {
	log.Logger = zerolog.New(os.Stdout).Level(zerolog.InfoLevel).With().Timestamp().Logger()

	if err := run(); err != nil {
		log.Error().Err(err).Msg("sample-agent failure")
		os.Exit(1)
	}
}
func run() error {
	role := flag.String("role", "go", "go, architecture or general")
	httpAddr := flag.String("http", "127.0.0.1:8081", "HTTP card/JSON-RPC address")
	grpcAddr := flag.String("grpc", "", "optional gRPC address")
	cert := flag.String("tls-cert", "", "TLS certificate file")
	key := flag.String("tls-key", "", "TLS key file")
	dev := flag.Bool("development", true, "allow plaintext only on numeric loopback")

	flag.Parse()

	if (*cert == "") != (*key == "") {
		return fmt.Errorf("both TLS files required")
	}

	scheme, grpcScheme := "http://", "grpc://"
	if *cert != "" {
		scheme, grpcScheme = "https://", "grpcs://"
	}

	if err := config.URL(scheme+*httpAddr, *dev, false); err != nil {
		return err
	}

	grpcURL := ""
	if *grpcAddr != "" {
		grpcURL = grpcScheme + *grpcAddr
		if err := config.URL(grpcURL, *dev, true); err != nil {
			return err
		}
	}

	h, err := demo.Handler(*role)
	if err != nil {
		return err
	}

	hs := &http.Server{Addr: *httpAddr, Handler: http.MaxBytesHandler(demo.Mux(h, demo.Card(*role, scheme+*httpAddr+"/invoke", grpcURL)), 1<<20), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 16 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errs := make(chan error, 2)

	var gs *grpc.Server

	if *grpcAddr != "" {
		l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *grpcAddr)
		if err != nil {
			return err
		}

		opts := []grpc.ServerOption{grpc.MaxRecvMsgSize(1 << 20), grpc.MaxSendMsgSize(1 << 20)}

		if *cert != "" {
			creds, err := credentials.NewServerTLSFromFile(*cert, *key)
			if err != nil {
				return errors.Join(err, l.Close())
			}

			opts = append(opts, grpc.Creds(creds))
		}

		gs = grpc.NewServer(opts...)

		a2agrpc.NewHandler(h).RegisterWith(gs)
		go func() { errs <- gs.Serve(l) }()

		defer gs.Stop()
	}

	go func() {
		if *cert != "" {
			errs <- hs.ListenAndServeTLS(*cert, *key)
		} else {
			errs <- hs.ListenAndServe()
		}
	}()

	log.Info().Str("role", *role).Str("listen", *httpAddr).Str("grpc", *grpcAddr).Msg("curated ADK agent started")

	select {
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}

	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	return hs.Shutdown(shutdown)
}
