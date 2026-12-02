package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
)

func TestPropertyQueryRejectsEmptyOrMalformedFilters(t *testing.T) {
	handler := NewServer(ServerOptions{Kernel: core.NewKernel(core.KernelOptions{})}).Handler()
	for _, path := range []string{"/api/v1/search", "/api/v1/builds"} {
		for _, query := range []string{"property=", "property=&property=qa.status%3Dapproved", "property=qa.status%3Dapproved&property=", "property=bare", "property==value"} {
			t.Run(path+"?"+query, func(t *testing.T) {
				res := httptest.NewRecorder()
				handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path+"?"+query, nil))
				var problem api.ProblemError
				if err := json.Unmarshal(res.Body.Bytes(), &problem); err != nil || res.Code != http.StatusBadRequest ||
					problem.Code != string(domain.ErrCodeInvalidInput) || problem.RequestID == "" {
					t.Fatalf("response = %d %s", res.Code, res.Body.String())
				}
			})
		}
	}
}
