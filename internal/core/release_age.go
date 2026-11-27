package core

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// PolicyFor reads the same repository snapshot for metadata and direct downloads.
func PolicyFor(rt spi.Runtime, repo domain.Repository) ProxyPolicy {
	if repo.Type == domain.RepoTypeProxy {
		if source, ok := rt.(interface {
			RepositoryProxyPolicy(domain.Repository) ProxyPolicy
		}); ok {
			return source.RepositoryProxyPolicy(repo)
		}
	}
	return ProxyPolicy{}
}

type ReleaseAge struct {
	Minutes int
	Now     time.Time
}

func ReleaseWindow(rt spi.Runtime, repo domain.Repository) ReleaseAge {
	return ReleaseAge{Minutes: PolicyFor(rt, repo).MinimumReleaseAgeMinutes, Now: time.Now()}
}

func (a ReleaseAge) Check(artifact string, published time.Time, status int) error {
	if a.Minutes == 0 {
		return nil
	}
	message := fmt.Sprintf("release time unknown for %s", artifact)
	if !published.IsZero() && a.Minutes > 0 && int64(a.Minutes) <= int64((1<<63-1)/time.Minute) {
		remaining := published.Add(time.Duration(a.Minutes) * time.Minute).Sub(a.Now)
		if remaining <= 0 {
			return nil
		}
		message = fmt.Sprintf("%s is cooling down for another %s", artifact, max(time.Second, remaining.Round(time.Second)))
	}
	return &domain.Error{Code: domain.ErrCodeQuarantined, Status: status, Message: message}
}

// ReleaseEvidenceContext excludes transient missing upstream evidence from the ordinary 404 cache.
type releaseEvidenceKey struct{}

func ReleaseEvidenceContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, releaseEvidenceKey{}, true)
}

// Evidence from a different registry cannot establish release time for this origin.
func ReleaseEvidencePath(repo domain.Repository, resource string) string {
	if repo.Upstream == nil || repo.Upstream.URL == "" {
		return resource
	}
	return fmt.Sprintf("%s.arka-evidence-%x", resource, sha256.Sum256([]byte(repo.Upstream.URL)))
}

func NoStore(w http.ResponseWriter) { w.Header().Set("Cache-Control", "no-store") }

// ReleaseAgeStore stores verified positive observations, keyed by repository, origin and evidence path.
// Implementations must return a miss for expired observations (six hours after verification).
type ReleaseAgeStore interface {
	GetReleaseTime(context.Context, domain.RepoID, string, string) (time.Time, bool, error)
	PutReleaseTime(context.Context, domain.RepoID, string, string, time.Time) error
}

// VerifyReleaseTime lets formats reuse positive evidence when the runtime
// supports it. Minimal runtimes can still verify against their upstream.
func VerifyReleaseTime(ctx context.Context, rt spi.Runtime, repo domain.Repository, path string, lookup func() (time.Time, error)) (time.Time, error) {
	if verifier, ok := rt.(interface {
		VerifiedReleaseTime(context.Context, domain.Repository, string, func() (time.Time, error)) (time.Time, error)
	}); ok {
		return verifier.VerifiedReleaseTime(ctx, repo, path, lookup)
	}
	return lookup()
}

// ObserveReleaseTime records a timestamp supplied by verified cached metadata.
// A changed timestamp for the same package must be evaluated as new evidence.
func ObserveReleaseTime(ctx context.Context, rt spi.Runtime, repo domain.Repository, path string, published time.Time) (time.Time, error) {
	if published.IsZero() {
		return published, nil
	}
	return VerifyReleaseTime(ctx, rt, repo, path+"\n"+published.UTC().Format(time.RFC3339Nano), func() (time.Time, error) {
		return published, nil
	})
}

type releaseTimeKey struct {
	repo         domain.RepoID
	origin, path string
}
type releaseTimeEntry struct{ published, expires time.Time }
type releaseTimeCache struct {
	mu      sync.Mutex
	entries map[releaseTimeKey]releaseTimeEntry
}

func (k *Kernel) VerifiedReleaseTime(ctx context.Context, repo domain.Repository, path string, lookup func() (time.Time, error)) (time.Time, error) {
	if repo.Upstream == nil {
		return time.Time{}, domain.InvalidState("release evidence requires an upstream")
	}
	origin := repo.Upstream.URL
	if store, ok := k.store.(ReleaseAgeStore); ok {
		published, found, err := store.GetReleaseTime(ctx, repo.ID, origin, path)
		if found || err != nil {
			return published, err
		}
		published, err = lookup()
		if err == nil && !published.IsZero() {
			err = store.PutReleaseTime(ctx, repo.ID, origin, path, published)
		}
		return published, err
	}
	cache := &k.proxyCache.releaseTimes
	key := releaseTimeKey{repo.ID, origin, path}
	now := k.proxyCache.now()
	cache.mu.Lock()
	ent, ok := cache.entries[key]
	cache.mu.Unlock()
	if ok && now.Before(ent.expires) {
		return ent.published, nil
	}
	published, err := lookup()
	if err != nil || published.IsZero() {
		return published, err
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.entries == nil {
		cache.entries = make(map[releaseTimeKey]releaseTimeEntry)
	}
	if len(cache.entries) >= 4096 {
		for expired := range cache.entries {
			delete(cache.entries, expired)
			break
		}
	}
	cache.entries[key] = releaseTimeEntry{published, now.Add(6 * time.Hour)}
	return published, nil
}
