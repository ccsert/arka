package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestShutdownWaitsForCanceledRequestsAndWorkerBeforePostgres(t *testing.T) {
	requestCleanup, finishRequests := context.WithCancel(context.Background())
	defer finishRequests()
	workerCleanup, finishWorker := context.WithCancel(context.Background())
	defer finishWorker()

	newListener := func() net.Listener {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		return listener
	}
	newServer := func() (*http.Server, <-chan struct{}, <-chan struct{}, <-chan struct{}) {
		started, canceled, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
		server := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
			defer close(finished)
			close(started)
			<-req.Context().Done()
			close(canceled)
			<-requestCleanup.Done()
		})}
		t.Cleanup(func() { _ = server.Close() })
		return server, started, canceled, finished
	}
	wait := func(done <-chan struct{}, name string) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %s", name)
		}
	}

	mainListener, metricsListener := newListener(), newListener()
	srv, httpStarted, httpCanceled, httpFinished := newServer()
	metrics, metricsStarted, metricsCanceled, metricsFinished := newServer()
	workerStarted, workerFinished := make(chan struct{}), make(chan struct{})
	kernelFinished := make(chan struct{})
	poolClosed := make(chan struct{})
	lifecycle := serverLifecycle{
		http: srv, metrics: metrics,
		worker: func(ctx context.Context) error {
			defer close(workerFinished)
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) < 12*time.Second {
				t.Errorf("worker has less than 12 seconds to finish cleanup")
			}
			close(workerStarted)
			return waitForShutdown(ctx, workerCleanup.Done())
		},
		kernel: func(ctx context.Context) error {
			defer close(kernelFinished)
			return waitForShutdown(ctx, workerFinished)
		},
		postgres: func() {
			defer close(poolClosed)
			for name, done := range map[string]<-chan struct{}{
				"HTTP handler": httpFinished, "metrics handler": metricsFinished,
				"worker cleanup": workerFinished, "kernel": kernelFinished,
			} {
				select {
				case <-done:
				default:
					t.Errorf("PostgreSQL closed before %s finished", name)
				}
			}
		},
	}
	serveErrors := make(chan error, 2)
	lifecycle.serve(srv, mainListener, serveErrors)
	lifecycle.serve(metrics, metricsListener, serveErrors)
	var connections []net.Conn
	for _, listener := range []net.Listener{mainListener, metricsListener} {
		conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		connections = append(connections, conn)
	}
	wait(httpStarted, "HTTP request")
	wait(metricsStarted, "metrics request")

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		lifecycle.shutdown(200*time.Millisecond, 25*time.Millisecond, 39*time.Second)
	}()
	t.Cleanup(func() { wait(shutdownDone, "test shutdown cleanup") })
	select {
	case <-workerStarted:
	case <-httpCanceled:
		t.Fatal("HTTP drain timed out before worker shutdown started")
	case <-time.After(3 * time.Second):
		t.Fatal("worker shutdown did not start")
	}
	wait(httpCanceled, "HTTP cancellation")
	wait(metricsCanceled, "metrics cancellation")

	for _, conn := range connections {
		if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		var data [1]byte
		if _, err := conn.Read(data[:]); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("connection remained open after forced shutdown: %v", err)
		}
	}
	finishWorker()
	wait(kernelFinished, "kernel shutdown")
	select {
	case <-poolClosed:
		t.Fatal("PostgreSQL closed while canceled requests were still cleaning up")
	case <-time.After(30 * time.Millisecond):
	}
	finishRequests()
	wait(poolClosed, "PostgreSQL close")
	wait(shutdownDone, "complete shutdown")
}

func TestShutdownKeepsPostgresOpenWhileOnlyWorkerIsRunning(t *testing.T) {
	workerCleanup, finishWorker := context.WithCancel(t.Context())
	defer finishWorker()
	workerDone, kernelDone, poolClosed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	lifecycle := serverLifecycle{
		http: &http.Server{}, metrics: &http.Server{},
		worker: func(ctx context.Context) error {
			defer close(workerDone)
			return waitForShutdown(ctx, workerCleanup.Done())
		},
		kernel: func(context.Context) error {
			close(kernelDone)
			return nil
		},
		postgres: func() {
			defer close(poolClosed)
			select {
			case <-workerDone:
			default:
				t.Error("PostgreSQL close began before worker cleanup finished")
			}
		},
	}
	serveErrors := make(chan error, 2)
	client := &http.Client{Timeout: time.Second}
	for _, server := range []*http.Server{lifecycle.http, lifecycle.metrics} {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = server.Close() })
		server.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})
		lifecycle.serve(server, listener, serveErrors)
		resp, err := client.Get("http://" + listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("handler returned HTTP %d", resp.StatusCode)
		}
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		// The short dependency budget starts kernel shutdown while the worker remains blocked.
		lifecycle.shutdown(time.Second, time.Second, 2*time.Second)
	}()
	t.Cleanup(func() {
		finishWorker()
		select {
		case <-shutdownDone:
		case <-time.After(3 * time.Second):
			t.Error("test shutdown cleanup did not finish")
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := waitForShutdown(ctx, kernelDone); err != nil {
		t.Fatal("kernel shutdown did not finish", err)
	}
	select {
	case <-poolClosed:
		t.Fatal("PostgreSQL closed while the worker was still cleaning up")
	case <-workerDone:
		t.Fatal("worker cleanup ended before it was released")
	case <-time.After(30 * time.Millisecond):
	}
	finishWorker()
	if err := waitForShutdown(ctx, poolClosed); err != nil {
		t.Fatal("PostgreSQL did not close after the worker exited", err)
	}
	if err := waitForShutdown(ctx, shutdownDone); err != nil {
		t.Fatal("shutdown did not finish", err)
	}
}

func TestDatabaseUsersCanDrainUntilHardDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	lifecycle := serverLifecycle{}
	workerDone := make(chan struct{})
	close(workerDone)
	lifecycle.drainDatabaseUsers(ctx, make(chan struct{}), workerDone)
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal("shutdown stopped waiting for database users before the hard deadline")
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
