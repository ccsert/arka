package core

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type ProxyObservation struct {
	At         time.Time
	DurationMS int64
	Status     int
	Reason     string
}

type ProxyStats struct {
	Since                                                                time.Time
	Hits, Misses, Missing, Negative, Revalidated, Stale, Errors, Blocked int64
	Last, Failure                                                        *ProxyObservation
}

// Keep per-repository observations off the Prometheus label set. The bounded
// window is local to the serving process and never stores URLs or error text.
const diagnosticCapacity = 2048

type proxyDiagnostics struct {
	mu    sync.Mutex
	stats map[domain.RepoID]ProxyStats
	order []domain.RepoID
	next  int
}
type diagnosticProbeKey struct{}

func (d *proxyDiagnostics) record(id domain.RepoID, result string, event *ProxyObservation) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stats == nil {
		d.stats = make(map[domain.RepoID]ProxyStats)
	}
	v, ok := d.stats[id]
	if !ok {
		if len(d.order) == diagnosticCapacity {
			delete(d.stats, d.order[d.next])
			d.order[d.next] = id
			d.next = (d.next + 1) % diagnosticCapacity
		} else {
			d.order = append(d.order, id)
		}
		v.Since = time.Now().UTC()
	}
	switch result {
	case "hit":
		v.Hits++
	case "miss":
		v.Misses++
	case "miss_not_found":
		v.Missing++
	case "negative_hit":
		v.Negative++
	case "revalidated":
		v.Revalidated++
	case "stale":
		v.Stale++
	case "error":
		v.Errors++
	case "blocked":
		v.Blocked++
	}
	if event != nil {
		v.Last = event
		if event.Reason != "" {
			v.Failure = event
		}
	}
	d.stats[id] = v
}

func (k *Kernel) recordCacheResult(repo domain.Repository, result string) {
	k.metrics.RecordProxyCache(repo.Format, result)
	k.proxyCache.diagnostics.record(repo.ID, result, nil)
}

func proxyObservation(start time.Time, status int, err error) ProxyObservation {
	v := ProxyObservation{At: time.Now().UTC(), DurationMS: time.Since(start).Milliseconds(), Status: status}
	var dns *net.DNSError
	var timeout net.Error
	var cert *tls.CertificateVerificationError
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout():
		v.Reason = "timeout"
	case errors.As(err, &dns):
		v.Reason = "dns"
	case errors.As(err, &cert):
		v.Reason = "certificate"
	case domain.IsCode(err, domain.ErrCodeForbidden):
		v.Reason = "policy"
	case err != nil:
		v.Reason = "connection"
	case status == 401 || status == 403 || status == 407:
		v.Reason = "credentials"
	case status == 429:
		v.Reason = "rateLimit"
	case status == 404 || status == 410:
		v.Reason = "missing"
	case status == 405 || status == 501:
		v.Reason = "unsupported"
	case status >= 500:
		v.Reason = "server"
	case status >= 400:
		v.Reason = "request"
	case status >= 300 && status != 304:
		v.Reason = "redirect"
	}
	return v
}

func (k *Kernel) ProxyDiagnostics(ctx context.Context, p domain.Principal, id domain.RepoID, probe bool) (ProxyStats, *ProxyObservation, error) {
	if err := auth.RequireAdmin(p); err != nil {
		return ProxyStats{}, nil, err
	}
	repo, err := k.store.GetRepository(ctx, id)
	if err != nil {
		return ProxyStats{}, nil, err
	}
	if repo.Type != domain.RepoTypeProxy || repo.Upstream == nil {
		return ProxyStats{}, nil, domain.InvalidInput("a configured proxy repository is required")
	}
	d := &k.proxyCache.diagnostics
	d.mu.Lock()
	stats := d.stats[id]
	d.mu.Unlock()
	if !probe {
		return stats, nil, nil
	}
	// The only possible target is the saved base URL. Use the same routing
	// rules, outbound policy, credentials, TLS and redirect checks as a read.
	if !repo.Online || k.RepositoryProxyPolicy(repo).OutboundBlocked {
		reason := "blocked"
		if !repo.Online {
			reason = "offline"
		}
		return stats, &ProxyObservation{At: time.Now().UTC(), Reason: reason}, nil
	}
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, diagnosticProbeKey{}, true), 5*time.Second)
	defer cancel()
	start := time.Now()
	up, err := k.FetchUpstreamWithOptions(ctx, repo, "", spi.UpstreamFetchOptions{Method: http.MethodHead, Discovery: true})
	status := 0
	if up != nil {
		status = up.StatusCode
		_ = up.Body.Close()
	}
	result := proxyObservation(start, status, err)
	return stats, &result, nil
}
