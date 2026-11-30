package protocol

import (
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/spi"
)

type protocolStatusWriter struct {
	http.ResponseWriter
	status int
}

func (w *protocolStatusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *protocolStatusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

func (w *protocolStatusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Router dispatches the Nexus-compatible and Distribution v2 data planes
// through the registered format drivers.
type Router struct {
	kernel *core.Kernel
	hosts  config.DistributionHostRoutes
}

func NewRouter(kernel *core.Kernel, hosts config.DistributionHostRoutes) *Router {
	return &Router{kernel: kernel, hosts: hosts}
}

func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	pullToken := distributionPullBearer(r)
	// Expected path: /repository/{repoName}/{relPath...}
	trimmed := strings.TrimPrefix(r.URL.Path, "/repository/")
	if trimmed == "" || trimmed == r.URL.Path {
		http.Error(w, "repository name required", http.StatusNotFound)
		return
	}

	var repoName, relPath string
	if idx := strings.IndexByte(trimmed, '/'); idx >= 0 {
		repoName = trimmed[:idx]
		relPath = trimmed[idx+1:]
	} else {
		repoName = trimmed
		relPath = ""
	}

	repo, err := rt.kernel.Store().GetRepositoryByName(r.Context(), repoName)
	if err != nil {
		if pullToken != "" {
			writeDistributionUnauthorized(w, "")
			return
		}
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			http.Error(w, "repository not found", http.StatusNotFound)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	driver, ok := rt.kernel.Formats().Get(repo.Format)
	if !ok {
		if pullToken != "" {
			writeDistributionUnauthorized(w, "")
			return
		}
		http.Error(w, "format driver unavailable", http.StatusNotImplemented)
		return
	}

	principal := auth.PrincipalFrom(r.Context())
	req := spi.ProtocolRequest{
		Repository: repo,
		RelPath:    relPath,
		Principal:  principal,
		BaseURL:    rt.kernel.BaseURL(),
	}

	start := time.Now()
	ctx, endSpan := rt.kernel.Tracer().StartSpan(r.Context(), "protocol.serve",
		observability.SpanAttr{Key: "repo.name", Value: repo.Name},
		observability.SpanAttr{Key: "repo.format", Value: repo.Format},
		observability.SpanAttr{Key: "repo.type", Value: string(repo.Type)},
	)
	scope := rt.kernel.AssetScope(repo, relPath, nil)
	if v2, isDistribution := driver.(distributionV2Driver); isDistribution {
		entry, err := rt.distributionEntry(r)
		if err != nil {
			endSpan(err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.BaseURL = entry.origin
		var resource spi.DistributionResource
		if restPath, ok := strings.CutPrefix(relPath, "v2/"); ok {
			resource, scope = distributionScope(v2, restPath)
		}
		scope.RepoDiscoveryOnly = relPath == "v2" || relPath == "v2/"
		if !rt.allowDistributionPull(r, pullToken, entry.origin, repo, resource) {
			endSpan(nil)
			writeDistributionUnauthorized(w, distributionResourceChallenge(r, entry.origin, repo.Name, resource))
			return
		}
	} else {
		if pullToken != "" {
			endSpan(nil)
			writeDistributionUnauthorized(w, "")
			return
		}
		scope.DeferWriteToPutAsset = (r.Method == http.MethodPost || r.Method == http.MethodPut) && scope.Name == ""
	}
	ctx = auth.WithResourceScope(ctx, scope)
	sw := &protocolStatusWriter{ResponseWriter: w}
	driver.Serve(sw, r.WithContext(ctx), req, rt.kernel)
	status := sw.status
	if status == 0 {
		status = http.StatusOK
	}
	endSpan(nil)
	rt.kernel.Metrics().ObserveHTTPRequest("protocol", repo.Format, string(repo.Type), r.Method, status, time.Since(start))
}
