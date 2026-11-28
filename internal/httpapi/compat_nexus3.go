package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerNexus3CompatStatus(status api.Nexus3CompatStatusResponse) {
	if len(status.Routes) == 0 {
		status.Routes = []api.Nexus3CompatRoute{}
	}
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getNexus3CompatStatus",
		Method:      http.MethodGet, Path: "/api/v1/platform/compat/nexus3",
		Summary: "Inspect the Nexus 3 REST compatibility adapter (admin only)",
		Tags:    []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*struct {
		Body api.Nexus3CompatStatusResponse
	}, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct {
			Body api.Nexus3CompatStatusResponse
		}{Body: status}, nil
	})
}

// Reserve an external service prefix outside the native router and SPA fallback.
func withCompatibilityPrefix(prefix string, compatibility, native http.Handler) http.Handler {
	if prefix == "" {
		return native
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(r.URL.Path, prefix) {
			if compatibility == nil {
				http.NotFound(w, r)
				return
			}
			compatibility.ServeHTTP(w, r)
			return
		}
		native.ServeHTTP(w, r)
	})
}
