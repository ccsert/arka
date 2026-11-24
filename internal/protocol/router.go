package protocol

import (
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Router mounts the unified Nexus-compatible data plane under /repository/{repo}/{path...}.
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
