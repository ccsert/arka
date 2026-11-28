package spi

import (
	"encoding/json"
	"errors"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"net/http"
)

// WritePolicyProblem shares the management error contract with native protocol routes.
func WritePolicyProblem(w http.ResponseWriter, err error) bool {
	de, ok := domain.AsError(err)
	if !ok || (de.LicensePolicy == nil && !errors.Is(err, domain.ErrWritePolicy)) {
		return false
	}
	if de.LicensePolicy != nil {
		w.Header().Set("X-Arka-Error-Code", string(de.Code))
		w.Header().Set("Cache-Control", "private, no-store")
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(de.Status)
	_ = json.NewEncoder(w).Encode(api.ProblemError{Type: "https://arka.dev/problems/" + string(de.Code), Title: http.StatusText(de.Status), Status: de.Status,
		Code: string(de.Code), Detail: de.Message, RequestID: w.Header().Get("X-Request-Id"), LicensePolicy: MapLicensePolicyProblem(de.LicensePolicy)})
	return true
}

func MapLicensePolicyProblem(v *domain.LicenseDownloadFailure) *api.LicensePolicyProblem {
	if v == nil {
		return nil
	}
	violations := make([]api.LicenseViolation, 0, len(v.Violations))
	for _, item := range v.Violations {
		if !item.Exempted {
			violations = append(violations, MapLicenseViolation(item))
		}
	}
	return &api.LicensePolicyProblem{RepoID: v.RepoID.String(), Mode: string(v.Mode), Violations: violations}
}

func MapLicenseViolation(row domain.LicenseViolation) api.LicenseViolation {
	return api.LicenseViolation(row)
}
