package core

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func TestProxyDiagnosticsBoundAndConcurrentResults(t *testing.T) {
	var d proxyDiagnostics
	first := domain.NewRepoID()
	d.record(first, "hit", nil)
	for range diagnosticCapacity - 1 {
		d.record(domain.NewRepoID(), "miss", nil)
	}
	last := domain.NewRepoID()
	var group sync.WaitGroup
	for range 16 {
		group.Add(1)
		go func() {
			defer group.Done()
			for range 100 {
				d.record(last, "hit", nil)
			}
		}()
	}
	group.Wait()
	if _, present := d.stats[first]; present || len(d.stats) != diagnosticCapacity || d.stats[last].Hits != 1600 {
		t.Fatal("unexpected eviction or dropped observations")
	}
	failed := proxyObservation(time.Now(), 503, nil)
	success := proxyObservation(time.Now(), 200, nil)
	d.record(last, "stale", &failed)
	d.record(last, "miss", &success)
	stats := d.stats[last]
	if stats.Failure.Status != 503 || stats.Last.Status != 200 || stats.Stale != 1 || stats.Misses != 1 {
		t.Fatal(stats)
	}
}

func TestProxyObservationDoesNotExposeUpstreamDetails(t *testing.T) {
	for _, tc := range []struct {
		status int
		err    error
		reason string
	}{
		{0, &url.Error{URL: "https://hidden.invalid", Err: &net.DNSError{Err: "private dns", Name: "hidden.invalid"}}, "dns"},
		{0, context.DeadlineExceeded, "timeout"},
		{0, &tls.CertificateVerificationError{Err: errors.New("private certificate")}, "certificate"},
		{0, domain.Forbidden("blocked path"), "policy"},
		{0, errors.New("private connection"), "connection"},
		{200, nil, ""}, {304, nil, ""}, {403, nil, "credentials"}, {407, nil, "credentials"}, {405, nil, "unsupported"}, {429, nil, "rateLimit"}, {503, nil, "server"},
	} {
		got := proxyObservation(time.Now(), tc.status, tc.err)
		if got.Reason != tc.reason || got.Status != tc.status {
			t.Fatalf("status=%d reason=%q want %q", tc.status, got.Reason, tc.reason)
		}
	}
}
