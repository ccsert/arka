package protocol

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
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

	start := time.Now()
	ctx, endSpan := rt.kernel.Tracer().StartSpan(r.Context(), "protocol.serve",
		observability.SpanAttr{Key: "repo.name", Value: repo.Name},
		observability.SpanAttr{Key: "repo.format", Value: repo.Format},
		observability.SpanAttr{Key: "repo.type", Value: string(repo.Type)},
	)
	scope := rt.kernel.AssetScope(repo, relPath, nil)
	if _, isDistribution := driver.(distributionV2Driver); isDistribution {
		if strings.HasPrefix(relPath, "v2/") {
			scope = distributionScope(strings.TrimPrefix(relPath, "v2/"))
		}
		scope.RepoDiscoveryOnly = relPath == "v2" || relPath == "v2/"
	} else {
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

// ServeV2Token implements the standard Docker / OCI Distribution Bearer Token endpoint (/v2/token).
// Supports Basic Auth (username:password or username:arkat_* API token) and returns a canonical arka1.* token.
func (rt *Router) ServeV2Token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	principal := auth.PrincipalFrom(r.Context())
	if !principal.Authenticated {
		w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"errors":[{"code":"UNAUTHORIZED","message":"authentication required"}]}`))
		return
	}

	user, err := rt.kernel.Store().GetUser(r.Context(), principal.UserID)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	token, exp, err := rt.kernel.Auth().IssueSessionToken(user)
	if err != nil {
		http.Error(w, "failed to issue token", http.StatusInternalServerError)
		return
	}

	now := time.Now().UTC()
	expiresIn := int(time.Until(exp).Seconds())
	if expiresIn < 60 {
		expiresIn = 60
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		IssuedAt    string `json:"issued_at"`
	}{
		Token:       token,
		AccessToken: token,
		ExpiresIn:   expiresIn,
		IssuedAt:    now.Format(time.RFC3339),
	})
}

// ServeV2 handles standard Docker / OCI Distribution v2 endpoints mounted at /v2/.
func (rt *Router) ServeV2(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")

	if r.URL.Path == "/v2/token" {
		rt.ServeV2Token(w, r)
		return
	}

	if r.URL.Path == "/v2" || r.URL.Path == "/v2/" {
		principal := auth.PrincipalFrom(r.Context())
		if !principal.Authenticated {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/v2/token",service="arka"`, strings.TrimRight(rt.kernel.BaseURL(), "/")))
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

	start := time.Now()
	ctx, endSpan := rt.kernel.Tracer().StartSpan(r.Context(), "protocol.serve_v2",
		observability.SpanAttr{Key: "repo.name", Value: repo.Name},
		observability.SpanAttr{Key: "repo.format", Value: repo.Format},
		observability.SpanAttr{Key: "repo.type", Value: string(repo.Type)},
	)
	ctx = auth.WithResourceScope(ctx, distributionScope(restPath))
	sw := &protocolStatusWriter{ResponseWriter: w}
	v2.ServeV2(sw, r.WithContext(ctx), repo, restPath, auth.PrincipalFrom(ctx), rt.kernel.BaseURL(), rt.kernel)
	status := sw.status
	if status == 0 {
		status = http.StatusOK
	}
	endSpan(nil)
	rt.kernel.Metrics().ObserveHTTPRequest("protocol", repo.Format, string(repo.Type), r.Method, status, time.Since(start))
}

func distributionScope(path string) auth.ResourceScope {
	clean := strings.Trim(path, "/")
	// Upload sessions and layer digests are shared by a repository. Image-scoped
	// callers cannot establish ownership of a session through its URL alone.
	_, session := strings.CutSuffix(clean, "/blobs/uploads")
	i := strings.LastIndex(clean, "/blobs/uploads/")
	if session || (i > 0 && !strings.Contains(clean[i+len("/blobs/uploads/"):], "/")) {
		return auth.ResourceScope{}
	}
	return auth.ResourceScope{Path: path, Name: distributionImage(clean), RepoDiscoveryOnly: clean == ""}
}

// Distribution paths end in image-specific registry operations.
func distributionImage(path string) string {
	path = strings.Trim(path, "/")
	if image, ok := strings.CutSuffix(path, "/tags/list"); ok {
		return image
	}
	for _, marker := range []string{"/blobs/", "/manifests/"} {
		if i := strings.LastIndex(path, marker); i > 0 && !strings.Contains(path[i+len(marker):], "/") {
			return path[:i]
		}
	}
	return ""
}
