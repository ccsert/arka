package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestShutdownForcesHTTPConnectionsClosedAndContinues(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	started := make(chan struct{})
	requestCanceled := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(requestCanceled)
	})}
	t.Cleanup(func() { _ = srv.Close() })
	metricsListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metricsListener.Close() })
	metrics := &http.Server{Handler: http.NotFoundHandler()}
	t.Cleanup(func() { _ = metrics.Close() })

	var phases []string
	checkPhase := func(name string) func(context.Context) error {
		return func(ctx context.Context) error {
			phases = append(phases, name)
			if deadline, ok := ctx.Deadline(); !ok || !time.Now().Before(deadline) || ctx.Err() != nil {
				t.Errorf("%s did not receive a fresh shutdown budget: %v", name, ctx.Err())
			}
			return nil
		}
	}
	lifecycle := serverLifecycle{
		http: srv, metrics: metrics, webhooks: checkPhase("webhooks"), kernel: checkPhase("kernel"), tracer: checkPhase("tracer"),
		worker: func(ctx context.Context) error {
			_ = checkPhase("worker")(ctx)
			if conn, err := net.DialTimeout("tcp", metricsListener.Addr().String(), time.Second); err == nil {
				_ = conn.Close()
				t.Error("the dedicated metrics listener was still open during worker shutdown")
			}
			return context.DeadlineExceeded
		},
		postgres: func() { phases = append(phases, "postgres") },
	}
	serveErrors := make(chan error, 2)
	lifecycle.serve(srv, listener, serveErrors)
	lifecycle.serve(metrics, metricsListener, serveErrors)

	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case err := <-serveErrors:
		t.Fatal(err)
	case <-time.After(time.Second):
		t.Fatal("request did not reach the HTTP handler")
	}

	const drainBudget = 25 * time.Millisecond
	drainStarted := time.Now()
	lifecycle.shutdown(drainBudget)
	if time.Since(drainStarted) < drainBudget {
		t.Fatal("HTTP did not get its graceful drain budget")
	}
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var data [1]byte
	if _, err := conn.Read(data[:]); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("HTTP connection remained open: %v", err)
	} else if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		t.Fatalf("HTTP connection was not closed: %v", err)
	}
	select {
	case <-requestCanceled:
	case <-time.After(time.Second):
		t.Fatal("force-closing the connection did not cancel its request")
	}
	if want := []string{"worker", "webhooks", "kernel", "tracer", "postgres"}; !slices.Equal(phases, want) {
		t.Fatalf("shutdown order = %v, want %v", phases, want)
	}
}

func TestPostgresCloseHasDeadline(t *testing.T) {
	release := make(chan struct{})
	closed := make(chan struct{})
	lifecycle := serverLifecycle{postgres: func() {
		defer close(closed)
		<-release
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	err := lifecycle.closePostgres(ctx)
	close(release)
	<-closed
	lifecycle.serving.Wait()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("closing PostgreSQL returned %v, want deadline exceeded", err)
	}
}
