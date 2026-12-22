package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/buildinfo"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/protocol"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/signing"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/webhooks"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
)

// managementAPIVersion identifies the /api/v1 contract independently of any binary build.
const managementAPIVersion = "1.0.0"

// problemDetail implements huma.StatusError so all errors emit a single canonical RFC 9457 envelope.
type problemDetail struct {
	References    []string                  `json:"references,omitempty"`
	Type          string                    `json:"type"`
	Title         string                    `json:"title"`
	Status        int                       `json:"status"`
	Code          string                    `json:"code"`
	Detail        string                    `json:"detail"`
	RequestID     string                    `json:"requestId"`
	Readiness     *api.ReadinessResponse    `json:"readiness,omitempty"`
	LicensePolicy *api.LicensePolicyProblem `json:"licensePolicy,omitempty"`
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
			var field *huma.ErrorDetail
			if errors.As(errs[0], &field) {
				// ErrorDetail.Error includes the rejected value, which can be a whole
				// credential-bearing object. Only expose the field name and constraint.
				detail = field.Location + " " + field.Message
			}
		}
		return &problemDetail{
			Type:   "https://arka.dev/problems/" + code,
			Title:  http.StatusText(status),
			Status: status,
			Code:   code,
			Detail: detail,
		}
	}
	huma.NewErrorWithContext = func(ctx huma.Context, status int, message string, errs ...error) huma.StatusError {
		out := huma.NewError(status, message, errs...).(*problemDetail)
		out.RequestID = auth.RequestIDFrom(ctx.Context())
		return out
	}
}

func toAPIError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	reqID := auth.RequestIDFrom(ctx)
	if de, ok := domain.AsError(err); ok {
		return &problemDetail{
			Type:          "https://arka.dev/problems/" + string(de.Code),
			Title:         http.StatusText(de.Status),
			Status:        de.Status,
			Code:          string(de.Code),
			Detail:        de.Message,
			References:    de.References,
			LicensePolicy: spi.MapLicensePolicyProblem(de.LicensePolicy),
			RequestID:     reqID,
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

const (
	livenessPath         = "/api/v1/health/live"
	metricsPath          = "/metrics"
	metricsModeDisabled  = "disabled"
	metricsModeMain      = "main"
	metricsModeDedicated = "dedicated"
)

// Server wraps the standard net/http handler and the Huma OpenAPI 3.1 API registry.
type Server struct {
	version           string
	kernel            *core.Kernel
	enterprise        spi.EnterpriseStore
	operations        spi.OperationsStore
	security          spi.SecurityStore
	securityService   *security.Service
	signingService    *signing.Service
	replicaID         string
	webhooks          *webhooks.Dispatcher
	retention         *retention.Service
	retentionInterval time.Duration
	oidc              *auth.OIDCService
	workloadOIDC      spi.WorkloadOIDCStore
	ldap              *auth.LDAPService
	metricsMode       string
	metricsAuthToken  string
	dedicatedMetrics  http.Handler
	mux               *http.ServeMux
	humaAPI           huma.API
	handler           http.Handler
	deniedAudits      deniedAuditLimiter
}

type ServerOptions struct {
	CompatibilityPrefix  string
	CompatibilityHandler http.Handler
	Nexus3CompatStatus   api.Nexus3CompatStatusResponse
	Hardening            config.HTTPHardening
	DistributionHosts    config.DistributionHostRoutes
	Kernel               *core.Kernel
	Enterprise           spi.EnterpriseStore
	Operations           spi.OperationsStore
	Security             spi.SecurityStore
	SecurityService      *security.Service
	SigningService       *signing.Service
	ReplicaID            string
	Webhooks             *webhooks.Dispatcher
	Retention            *retention.Service
	RetentionInterval    time.Duration
	OIDC                 *auth.OIDCService
	WorkloadOIDC         spi.WorkloadOIDCStore
	LDAP                 *auth.LDAPService
	ConsoleDistDir       string
	DisableMetrics       bool
	DedicatedMetrics     bool
	MetricsAuthToken     string
}

func NewServer(opts ServerOptions) *Server {
	mux := http.NewServeMux()
	humaCfg := huma.DefaultConfig("Arka Management API", managementAPIVersion)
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
	humaCfg.Transformers = append(humaCfg.Transformers, filterAPITokenRepositoryActions)

	humaAPI := humago.New(mux, humaCfg)
	var s *Server
	humaAPI.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		if s != nil {
			s.auditSafetyNetMiddleware(ctx, next)
			return
		}
		next(ctx)
	})
	humaAPI.UseMiddleware(enforceAPITokenScope)

	s = &Server{
		version:    buildinfo.Current().Version,
		kernel:     opts.Kernel,
		enterprise: opts.Enterprise,
		operations: opts.Operations,
		security:   opts.Security, securityService: opts.SecurityService, signingService: opts.SigningService,
		replicaID:         opts.ReplicaID,
		webhooks:          opts.Webhooks,
		retention:         opts.Retention,
		retentionInterval: opts.RetentionInterval,
		oidc:              opts.OIDC,
		workloadOIDC:      opts.WorkloadOIDC,
		ldap:              opts.LDAP,
		metricsMode:       metricsModeDisabled,
		metricsAuthToken:  strings.TrimSpace(opts.MetricsAuthToken),
		mux:               mux,
		humaAPI:           humaAPI,
	}

	s.registerSystemRoutes()
	s.registerBrandingRoutes()
	s.registerNexus3CompatStatus(opts.Nexus3CompatStatus)
	s.registerDirectoryDeleteRoutes()
	s.registerNamedReferenceDelete()
	s.registerIdentityRoutes()
	s.registerWorkloadOIDCRoutes()
	s.registerRBACRoutes()
	s.registerRepositoryRoutes()
	s.registerSearchRoutes()
	s.registerAssetPropertyRoutes()
	s.registerBuildRoutes()
	s.registerStoragePoolRoutes()
	s.registerGovernanceRoutes()
	s.registerOperationsRoutes()
	s.registerSecurityRoutes()
	s.registerMigrationRoutes()
	s.registerEnterpriseRoutes()

	// Reserve /metrics on the main listener even when the Console SPA is mounted.
	mainMetrics := http.NotFoundHandler()
	// Mount unified Nexus-compatible data plane (/repository/{repo}/{path...}) and OCI Distribution v2 (/v2/).
	if opts.Kernel != nil {
		protoRouter := protocol.NewRouter(opts.Kernel, opts.DistributionHosts)
		mux.Handle("/repository/", protoRouter)
		mux.HandleFunc("/browse/", protoRouter.ServeIndex)
		mux.HandleFunc("/v2", protoRouter.ServeV2)
		mux.HandleFunc("/v2/", protoRouter.ServeV2)

		if !opts.DisableMetrics {
			metrics := opts.Kernel.Metrics().Handler()
			if opts.DedicatedMetrics {
				s.metricsMode = metricsModeDedicated
				metricsMux := http.NewServeMux()
				metricsMux.Handle(metricsPath, s.wrapMetricsHandler(metrics, false))
				s.dedicatedMetrics = metricsMux
			} else {
				s.metricsMode = metricsModeMain
				mainMetrics = s.wrapMetricsHandler(metrics, true)
			}
		}
	}
	mux.Handle(metricsPath, mainMetrics)

	// Optional static Console SPA hosting when built dist directory is provided.
	if opts.ConsoleDistDir != "" {
		mux.Handle("/", spaFileServer(opts.ConsoleDistDir))
	}

	var compatibility http.Handler
	if opts.CompatibilityHandler != nil {
		compatibility = s.withMiddleware(opts.CompatibilityHandler, true)
	}
	dispatch := withCompatibilityPrefix(opts.CompatibilityPrefix, compatibility, s.withMiddleware(mux, false))
	basicLimitPrefix := ""
	if compatibility != nil {
		basicLimitPrefix = opts.CompatibilityPrefix
	}
	s.handler = withHardening(opts.Hardening, dispatch, basicLimitPrefix)
	return s
}

func (s *Server) validMetricsToken(r *http.Request) bool {
	scheme, token, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	return s.metricsAuthToken != "" && strings.EqualFold(scheme, "Bearer") &&
		subtle.ConstantTimeCompare([]byte(strings.TrimSpace(token)), []byte(s.metricsAuthToken)) == 1
}

func (s *Server) wrapMetricsHandler(next http.Handler, allowAdmin bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.metricsAuthToken != "" && !s.validMetricsToken(r) &&
			(!allowAdmin || auth.RequireAdmin(auth.PrincipalFrom(r.Context())) != nil) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Arka Metrics"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) Handler() http.Handler { return s.handler }

// DedicatedMetricsHandler returns the metrics-only handler when it needs its own listener.
func (s *Server) DedicatedMetricsHandler() http.Handler { return s.dedicatedMetrics }

// OpenAPIJSON renders the exact Code-First OpenAPI 3.1 specification.
func (s *Server) OpenAPIJSON() ([]byte, error) {
	return json.MarshalIndent(s.humaAPI.OpenAPI(), "", "  ")
}

type statusCaptureWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusCaptureWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCaptureWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusCaptureWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (s *Server) withMiddleware(next http.Handler, protocolAuth bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ctx := auth.WithAuditTracker(core.WithRoutingQuery(r.Context(), r.URL.RawQuery))
		reqID := auth.RequestIDFrom(ctx)

		var endSpan func(error)
		if s.kernel != nil && s.kernel.Tracer() != nil {
			ctx = s.kernel.Tracer().ExtractHTTP(ctx, r)
			ctx, endSpan = s.kernel.Tracer().StartSpan(ctx, "http.request",
				observability.SpanAttr{Key: "http.method", Value: r.Method},
				observability.SpanAttr{Key: "http.path", Value: r.URL.Path},
			)
		}

		sw := &statusCaptureWriter{ResponseWriter: w}
		defer func() {
			status := sw.status
			if status == 0 {
				status = http.StatusOK
			}
			if endSpan != nil {
				if status >= 500 {
					endSpan(errors.New(http.StatusText(status)))
				} else {
					endSpan(nil)
				}
			}
			// Protocol plane records its own rich format/repo_type labels inside protocol.Router.
			if s.kernel != nil && strings.HasPrefix(r.URL.Path, "/api/v1/") {
				s.kernel.Metrics().ObserveHTTPRequest("management", "api", "system", r.Method, status, time.Since(start))
			}
		}()

		// Authenticate once at the boundary for both /api/v1/* and /repository/*.
		// Liveness stays independent of authentication and PostgreSQL. A static scrape
		// token and session-issuing login/OIDC requests also bypass Arka token validation.
		isLiveness := !protocolAuth && r.URL.Path == livenessPath && (r.Method == http.MethodGet || r.Method == http.MethodHead)
		skipMetricsAuth := !protocolAuth && r.URL.Path == metricsPath && (s.metricsMode != metricsModeMain || s.validMetricsToken(r))
		distributionPull := !protocolAuth && protocol.HasDistributionPullBearer(r)
		if s.kernel != nil && !isLiveness && !skipMetricsAuth && !loginExchange(r) && !distributionPull {
			authenticate := s.kernel.Auth().AuthenticateRequest
			if protocolAuth {
				authenticate = s.kernel.Auth().AuthenticateArtifactRequest
			}
			principal, err := authenticate(ctx, r)
			if err != nil {
				// Invalid explicit Authorization header fails closed immediately.
				if protocolAuth || strings.HasPrefix(r.URL.Path, "/browse/") || strings.HasPrefix(r.URL.Path, "/repository/") || r.URL.Path == "/v2" || strings.HasPrefix(r.URL.Path, "/v2/") {
					sw.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
					http.Error(sw, "unauthorized", http.StatusUnauthorized)
					return
				}
				detail := "authentication failed"
				if problem, ok := domain.AsError(err); ok {
					detail = problem.Message
				}
				if strings.HasPrefix(r.URL.Path, "/api/v1/") {
					clientIP := auth.ClientIPFrom(ctx)
					if s.allowDeniedAudit(clientIP, r.URL.Path) {
						s.recordAudit(ctx, "anonymous", "auth.authenticate.failed", "auth", "global", "denied", authFailureAuditDetail{
							Method:   r.Method,
							Path:     r.URL.Path,
							Reason:   detail,
							ClientIP: clientIP,
						})
					}
				}
				sw.Header().Set("Content-Type", "application/problem+json")
				sw.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(sw).Encode(api.ProblemError{
					Type:      "https://arka.dev/problems/unauthorized",
					Title:     "Unauthorized",
					Status:    http.StatusUnauthorized,
					Code:      string(domain.ErrCodeUnauthorized),
					Detail:    detail,
					RequestID: reqID,
				})
				return
			}
			ctx = auth.WithPrincipal(ctx, principal)
		}

		next.ServeHTTP(sw, r.WithContext(ctx))
	})
}

func spaFileServer(distDir string) http.Handler {
	abs, _ := filepath.Abs(distDir)
	fsHandler := http.FileServer(http.Dir(abs))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		candidate := filepath.Join(abs, clean)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			if strings.HasPrefix(r.URL.Path, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else if clean == "index.html" {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fsHandler.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, filepath.Join(abs, "index.html"))
	})
}
