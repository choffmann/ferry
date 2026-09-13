package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/choffmann/ferry/internal/chaos"
	"github.com/choffmann/ferry/internal/config"
	"github.com/choffmann/ferry/internal/domain"
	"github.com/choffmann/ferry/internal/httpapi"
	"github.com/choffmann/ferry/internal/obs"
	"github.com/choffmann/ferry/internal/payments"
	"github.com/choffmann/ferry/internal/store"
	"github.com/choffmann/ferry/internal/ticket"
)

const (
	leakInterval        = 6 * time.Second
	paymentsPingTimeout = 2 * time.Second
)

// drainDelay covers the time a load balancer needs to take this instance out of
// rotation after the signal. It is a variable so the tests do not have to wait
// it out. Together with shutdownTimeout it stays under the ten seconds after
// which docker stop turns to SIGKILL.
var drainDelay = 3 * time.Second

const shutdownTimeout = 5 * time.Second

func runServe(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stdout)
	addr := fs.String("addr", "", "address to listen on, overrides PORT")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}

	logger := obs.NewLogger(stdout)

	info := obs.Version()
	if !info.Stamped() {
		logger.Warn("build info missing, /version answers with empty fields, " +
			"stamp the binary with -ldflags at build time")
	}

	zone, err := domain.LoadZone()
	if err != nil {
		return err
	}

	passes, err := ticket.NewStore(cfg.TicketsDir)
	if err != nil {
		return err
	}

	pool, err := store.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	chaosStore := chaos.NewMemoryStore()
	leaker := chaos.NewLeaker(chaosStore, leakInterval)
	go leaker.Run(ctx)

	var stopping atomic.Bool

	deps := httpapi.Deps{
		Repo:         store.NewPostgresStore(pool, zone),
		Chaos:        chaosStore,
		AdminToken:   cfg.AdminToken,
		Logger:       logger,
		Passes:       passes,
		Ping:         pool.Ping,
		Config:       cfg.Effective(),
		ShuttingDown: stopping.Load,
	}
	if cfg.PaymentsURL != "" {
		deps.PaymentsPing = payments.NewClient(cfg.PaymentsURL, paymentsPingTimeout).Ping
	}
	handler := httpapi.NewRouter(deps)

	listenOn := *addr
	if listenOn == "" {
		listenOn = fmt.Sprintf(":%d", cfg.Port)
	}
	ln, err := net.Listen("tcp", listenOn)
	if err != nil {
		return err
	}

	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	logger.Info("ferry is starting",
		"addr", ln.Addr().String(), "version", info.Version, "commit", info.Commit,
		"tickets_dir", passes.Dir())

	serveErr := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
		stopping.Store(true)
		logger.Info("ferry is draining, readiness is now failing", "for", drainDelay.String())
		time.Sleep(drainDelay)

		// The drain has already spent part of net/http's own five second window
		// for a freshly dialed idle connection, so Shutdown does not have to
		// wait it out on its own.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		logger.Info("ferry is stopping")
		return srv.Shutdown(shutdownCtx)
	}
}
