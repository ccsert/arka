package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/protocol"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/webhooks"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/google/uuid"
)

const Version = "0.1.0"

// problemDetail implements huma.StatusError so all errors emit a single canonical RFC 9457 envelope.
type problemDetail struct {
	Type      string `json:"type"`
	Title     string `json:"title"`
	Status    int    `json:"status"`
	Code      string `json:"code"`
	Detail    string `json:"detail"`
	RequestID string `json:"requestId"`
}

func (p *problemDetail) Error() string  { return p.Detail }
func (p *problemDetail) GetStatus() int { return p.Status }

func init() {
	huma.NewError = func(status int, message string, errs ...error) huma.StatusError {
		code := string(domain.ErrCodeInvalidInput)
		if status == http.StatusUnauthorized {
			code = string(domain.ErrCodeUnauthorized)
		} else if status == http.StatusForbidden {
			code = string(domain.ErrCodeForbidden)
		} else if status == http.StatusNotFound {
			code = string(domain.ErrCodeNotFound)
		} else if status >= 500 {
			code = string(domain.ErrCodeInternal)
		}
		detail := message
		if len(errs) > 0 && errs[0] != nil {
			detail = errs[0].Error()
		}
		return &problemDetail{
			Type:   "https://arka.dev/problems/" + code,
			Title:  http.StatusText(status),
			Status: status,
			Code:   code,
			Detail: detail,
		}
	}
}

func toAPIError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	reqID := auth.RequestIDFrom(ctx)
	if de, ok := domain.AsError(err); ok {
		return &problemDetail{
			Type:      "https://arka.dev/problems/" + string(de.Code),
			Title:     http.StatusText(de.Status),
			Status:    de.Status,
			Code:      string(de.Code),
			Detail:    de.Message,
			RequestID: reqID,
		}
	}
	var se huma.StatusError
	if errors.As(err, &se) {
		return se
	}
	return &problemDetail{
		Type:      "https://arka.dev/problems/" + string(domain.ErrCodeInternal),
		Title:     http.StatusText(http.StatusInternalServerError),
		Status:    http.StatusInternalServerError,
		Code:      string(domain.ErrCodeInternal),
		Detail:    "internal server error",
		RequestID: reqID,
	}
}

// Server wraps the standard net/http handler and the Huma OpenAPI 3.1 API registry.
type Server struct {
	kernel     *core.Kernel
	enterprise spi.EnterpriseStore
	webhooks   *webhooks.Dispatcher
	retention  *retention.Service
	oidc       *auth.OIDCService
	mux        *http.ServeMux
	humaAPI    huma.API
	handler    http.Handler
}

type ServerOptions struct {
	Kernel         *core.Kernel
	Enterprise     spi.EnterpriseStore
	Webhooks       *webhooks.Dispatcher
	Retention      *retention.Service
	OIDC           *auth.OIDCService
	ConsoleDistDir string
}

func NewServer(opts ServerOptions) *Server {
	mux := http.NewServeMux()
	humaCfg := huma.DefaultConfig("Arka Management API", Version)
	humaCfg.Info.Description = "Code-First OpenAPI 3.1 contract for Arka — cloud-native artifact registry with Nexus 3 compatibility."
	humaCfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"bearerAuth": {
			Type:         "http",
			Scheme:       "bearer",
			BearerFormat: "Arka Session or API Token",
		},
		"basicAuth": {
			Type:   "http",
			Scheme: "basic",
		},
	}
	// OpenAPI docs available at /api/v1/docs and /api/v1/openapi.json.
	humaCfg.DocsPath = "/api/v1/docs"
	humaCfg.OpenAPIPath = "/api/v1/openapi"
	humaCfg.SchemasPath = "/api/v1/schemas"

	humaAPI := humago.New(mux, humaCfg)

	s := &Server{
		kernel:     opts.Kernel,
		enterprise: opts.Enterprise,
		webhooks:   opts.Webhooks,
		retention:  opts.Retention,
		oidc:       opts.OIDC,
		mux:        mux,
		humaAPI:    humaAPI,
	}

	s.registerSystemRoutes()
	s.registerIdentityRoutes()
	s.registerRepositoryRoutes()
	s.registerMigrationRoutes()
	s.registerEnterpriseRoutes()

	// Mount unified Nexus-compatible data plane (/repository/{repo}/{path...}) and OCI Distribution v2 (/v2/).
	if opts.Kernel != nil {
		protoRouter := protocol.NewRouter(opts.Kernel)
		mux.Handle("/repository/", protoRouter)
		mux.HandleFunc("/v2", protoRouter.ServeV2)
		mux.HandleFunc("/v2/", protoRouter.ServeV2)
	}

	// Optional static Console SPA hosting when built dist directory is provided.
	if opts.ConsoleDistDir != "" {
		mux.Handle("/", spaFileServer(opts.ConsoleDistDir))
	}

	s.handler = s.withMiddleware(mux)
	return s
}

func (s *Server) Handler() http.Handler { return s.handler }

// OpenAPIJSON renders the exact Code-First OpenAPI 3.1 specification.
func (s *Server) OpenAPIJSON() ([]byte, error) {
	return json.MarshalIndent(s.humaAPI.OpenAPI(), "", "  ")
}

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" {
			reqID = uuid.NewString()
		}
		w.Header().Set("X-Request-Id", reqID)
		ctx := auth.WithRequestID(r.Context(), reqID)

		// Authenticate once at the boundary for both /api/v1/* and /repository/*.
		if s.kernel != nil {
			principal, err := s.kernel.Auth().AuthenticateRequest(ctx, r)
			if err != nil {
				// Invalid explicit Authorization header fails closed immediately.
				if strings.HasPrefix(r.URL.Path, "/repository/") || r.URL.Path == "/v2" || strings.HasPrefix(r.URL.Path, "/v2/") {
					w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(api.ProblemError{
					Type:      "https://arka.dev/problems/unauthorized",
					Title:     "Unauthorized",
					Status:    http.StatusUnauthorized,
					Code:      string(domain.ErrCodeUnauthorized),
					Detail:    err.Error(),
					RequestID: reqID,
				})
				return
			}
			ctx = auth.WithPrincipal(ctx, principal)
		}

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func spaFileServer(distDir string) http.Handler {
	abs, _ := filepath.Abs(distDir)
	fsHandler := http.FileServer(http.Dir(abs))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		candidate := filepath.Join(abs, clean)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			fsHandler.ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(abs, "index.html"))
	})
}
