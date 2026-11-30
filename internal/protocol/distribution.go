package protocol

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/spi"
)

// distributionV2Driver is the optional capability for the Distribution data plane.
type distributionV2Driver interface {
	V2Resource(restPath string) (spi.DistributionResource, error)
	ServeV2(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, unprefixed bool, rt spi.Runtime)
}

type distributionEntry struct {
	origin string
	route  config.DistributionHostRoute
	mapped bool
}

func (rt *Router) distributionEntry(r *http.Request) (distributionEntry, error) {
	trusted := auth.IsTrustedProxy(r.Context())
	host := r.Host
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if trusted {
		if forwarded := r.Header.Values("X-Forwarded-Host"); len(forwarded) != 0 {
			if len(forwarded) != 1 {
				return distributionEntry{}, fmt.Errorf("invalid X-Forwarded-Host")
			}
			host = strings.TrimSpace(forwarded[0])
		}
		if forwarded := r.Header.Values("X-Forwarded-Proto"); len(forwarded) != 0 {
			if len(forwarded) != 1 {
				return distributionEntry{}, fmt.Errorf("invalid X-Forwarded-Proto")
			}
			scheme = strings.ToLower(strings.TrimSpace(forwarded[0]))
			if scheme != "http" && scheme != "https" {
				return distributionEntry{}, fmt.Errorf("invalid X-Forwarded-Proto")
			}
		}
	}
	key, authority, valid := config.DistributionAuthority(host)
	if !valid {
		if trusted {
			return distributionEntry{}, fmt.Errorf("invalid registry authority")
		}
		return distributionEntry{origin: rt.kernel.BaseURL()}, nil
	}
	route, mapped := rt.hosts[key]
	if trusted || mapped {
		return distributionEntry{origin: scheme + "://" + authority, route: route, mapped: mapped}, nil
	}
	return distributionEntry{origin: rt.kernel.BaseURL()}, nil
}

func (rt *Router) distributionRepository(ctx context.Context, name string) (domain.Repository, distributionV2Driver, error) {
	repo, err := rt.kernel.Store().GetRepositoryByName(ctx, name)
	if err != nil {
		return domain.Repository{}, nil, err
	}
	driver, ok := rt.kernel.Formats().Get(repo.Format)
	if !ok {
		return domain.Repository{}, nil, &domain.Error{Status: http.StatusNotImplemented, Message: "format driver unavailable"}
	}
	v2, ok := driver.(distributionV2Driver)
	if !ok {
		return domain.Repository{}, nil, domain.NotFound("repository does not support the Distribution v2 protocol")
	}
	return repo, v2, nil
}

func writeDistributionLookupError(w http.ResponseWriter, err error, origin, token string) {
	if token != "" {
		writeDistributionUnauthorized(w, spi.DistributionBearerChallenge(origin, ""))
		return
	}
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[{"code":"NAME_UNKNOWN","message":"repository not found"}]}`))
		return
	}
	if de, ok := domain.AsError(err); ok && de.Status == http.StatusNotImplemented {
		http.Error(w, de.Message, de.Status)
		return
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func distributionRead(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

func distributionWrite(method string) bool {
	return method == http.MethodPost || method == http.MethodPatch || method == http.MethodPut || method == http.MethodDelete
}

// ServeV2 dispatches the Distribution discovery, token and repository endpoints.
func (rt *Router) ServeV2(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	entry, err := rt.distributionEntry(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	switch r.URL.Path {
	case "/v2/token":
		rt.serveDistributionToken(w, r, entry)
		return
	case "/v2", "/v2/":
		if !auth.PrincipalFrom(r.Context()).Authenticated {
			writeDistributionUnauthorized(w, spi.DistributionBearerChallenge(entry.origin, ""))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
		return
	}

	restPath := strings.TrimPrefix(r.URL.Path, "/v2/")
	repoName := entry.route.ReadRepository
	if !entry.mapped {
		repoName, restPath, _ = strings.Cut(restPath, "/")
	} else if distributionWrite(r.Method) && entry.route.WriteRepository != "" {
		repoName = entry.route.WriteRepository
	}
	token := distributionPullBearer(r)
	repo, driver, err := rt.distributionRepository(r.Context(), repoName)
	if err != nil {
		writeDistributionLookupError(w, err, entry.origin, token)
		return
	}

	resource, scope := distributionScope(driver, restPath)
	if entry.mapped && resource.Upload && entry.route.WriteRepository != "" && entry.route.WriteRepository != repoName {
		repo, driver, err = rt.distributionRepository(r.Context(), entry.route.WriteRepository)
		if err != nil {
			writeDistributionLookupError(w, err, entry.origin, token)
			return
		}
		resource, scope = distributionScope(driver, restPath)
	}
	if !rt.allowDistributionPull(r, token, entry.origin, repo, resource) {
		prefix := repo.Name
		if entry.mapped {
			prefix = ""
		}
		writeDistributionUnauthorized(w, distributionResourceChallenge(r, entry.origin, prefix, resource))
		return
	}

	start := time.Now()
	ctx, endSpan := rt.kernel.Tracer().StartSpan(r.Context(), "protocol.serve_v2",
		observability.SpanAttr{Key: "repo.name", Value: repo.Name},
		observability.SpanAttr{Key: "repo.format", Value: repo.Format},
		observability.SpanAttr{Key: "repo.type", Value: string(repo.Type)},
	)
	ctx = auth.WithResourceScope(ctx, scope)
	sw := &protocolStatusWriter{ResponseWriter: w}
	driver.ServeV2(sw, r.WithContext(ctx), spi.ProtocolRequest{
		Repository: repo,
		RelPath:    restPath,
		Principal:  auth.PrincipalFrom(ctx),
		BaseURL:    entry.origin,
	}, entry.mapped, rt.kernel)
	status := sw.status
	if status == 0 {
		status = http.StatusOK
	}
	endSpan(nil)
	rt.kernel.Metrics().ObserveHTTPRequest("protocol", repo.Format, string(repo.Type), r.Method, status, time.Since(start))
}

func distributionScope(driver distributionV2Driver, path string) (spi.DistributionResource, auth.ResourceScope) {
	resource, err := driver.V2Resource(path)
	// Upload sessions and layer digests are repository-wide storage. An image
	// in an upload URL alone cannot prove ownership of the session or its blob.
	if err != nil || !auth.ValidResourcePath(path) {
		return spi.DistributionResource{}, auth.ResourceScope{}
	}
	if resource.Upload {
		return resource, auth.ResourceScope{}
	}
	return resource, auth.ResourceScope{Path: path, Name: resource.Image, RepoDiscoveryOnly: strings.Trim(path, "/") == ""}
}

func distributionResourceChallenge(r *http.Request, origin, prefix string, resource spi.DistributionResource) string {
	action := "pull"
	if resource.Upload || distributionWrite(r.Method) {
		action = "push"
	}
	return spi.DistributionBearerChallenge(origin, spi.DistributionRepositoryScope(prefix, resource.Image, action))
}
