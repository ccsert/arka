// arka-scanner catalogs artifact contents and scans the SBOM against Grype.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/ccsert/arka/internal/buildinfo"
	"github.com/ccsert/arka/internal/scanner"
)

func main() {
	if err := run(); err != nil {
		slog.Error("arka-scanner stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := scanner.LoadConfig()
	if err != nil {
		return err
	}
	scans, err := scanner.New(cfg)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var wg sync.WaitGroup
	wg.Go(func() { scans.RefreshLoop(ctx) })
	server := &http.Server{
		Handler: scans.Handler(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: cfg.Timeout + 5*time.Second, WriteTimeout: cfg.Timeout + 10*time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	closed := make(chan error, 1)
	wg.Go(func() { closed <- server.Serve(listener) })
	build := buildinfo.Current()
	slog.Info("arka-scanner listening", "addr", listener.Addr(), "version", build.Version, "commit", build.Commit, "buildDate", build.BuildDate)
	select {
	case err = <-closed:
		stop()
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err = server.Shutdown(shutdownCtx)
		cancel()
		if err != nil {
			_ = server.Close()
		}
		<-closed
	}
	wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
