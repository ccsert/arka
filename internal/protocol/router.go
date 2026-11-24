package protocol

import (
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// distributionV2Driver is an optional capability implemented by OCI/Docker format drivers
// so the protocol router can mount standard Docker /v2/{repo}/... without importing any format package.
type distributionV2Driver interface {
	ServeV2(w http.ResponseWriter, r *http.Request, repo domain.Repository, restPath string, principal domain.Principal, baseURL string, rt spi.Runtime)
}

// Router mounts the unified Nexus-compatible data plane under /repository/{repo}/{path...}
// and standard OCI Distribution v2 under /v2/{repo}/...
// It contains zero format-specific switches; all behavior is dispatched dynamically via spi.FormatRegistry.
type Router struct {
	kernel *core.Kernel
}

func NewRouter(kernel *core.Kernel) *Router {
	return &Router{kernel: kernel}
}

func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			http.Error(w, "repository not found", http.StatusNotFound)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	driver, ok := rt.kernel.Formats().Get(repo.Format)
	if !ok {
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

	driver.Serve(w, r, req, rt.kernel)
}

// ServeV2 handles standard Docker / OCI Distribution v2 endpoints mounted at /v2/.
func (rt *Router) ServeV2(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")

	if r.URL.Path == "/v2" || r.URL.Path == "/v2/" {
		principal := auth.PrincipalFrom(r.Context())
		if !principal.Authenticated {
			w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"errors":[{"code":"UNAUTHORIZED","message":"authentication required"}]}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
		return
	}

	trimmed := strings.TrimPrefix(r.URL.Path, "/v2/")
	var repoName, restPath string
	if idx := strings.IndexByte(trimmed, '/'); idx >= 0 {
		repoName = trimmed[:idx]
		restPath = trimmed[idx+1:]
	} else {
		repoName = trimmed
		restPath = ""
	}

	repo, err := rt.kernel.Store().GetRepositoryByName(r.Context(), repoName)
	if err != nil {
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errors":[{"code":"NAME_UNKNOWN","message":"repository not found"}]}`))
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	driver, ok := rt.kernel.Formats().Get(repo.Format)
	if !ok {
		http.Error(w, "format driver unavailable", http.StatusNotImplemented)
		return
	}
	v2, ok := driver.(distributionV2Driver)
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[{"code":"NAME_UNKNOWN","message":"repository does not support OCI v2 protocol"}]}`))
		return
	}

	v2.ServeV2(w, r, repo, restPath, auth.PrincipalFrom(r.Context()), rt.kernel.BaseURL(), rt.kernel)
}
