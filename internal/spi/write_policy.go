package spi

import (
	"encoding/json"
	"errors"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"net/http"
)

// WritePolicyProblem shares the management error contract with native upload routes.
func WritePolicyProblem(w http.ResponseWriter, err error) bool {
	de, ok := domain.AsError(err)
	if !ok || !errors.Is(err, domain.ErrWritePolicy) {
		return false
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(de.Status)
	_ = json.NewEncoder(w).Encode(api.ProblemError{Type: "https://arka.dev/problems/" + string(de.Code), Title: http.StatusText(de.Status), Status: de.Status, Code: string(de.Code), Detail: de.Message, RequestID: w.Header().Get("X-Request-Id")})
	return true
}
