package oci

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const tokenServiceName = "arka"

// TokenResponse is the standard Docker Registry v2 / OCI Bearer token JSON payload.
type TokenResponse struct {
	Token       string `json:"token"`
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
	IssuedAt    string `json:"issued_at"`
}

// BuildBearerChallenge constructs a standard Docker Registry v2 WWW-Authenticate Bearer challenge:
//
//	Bearer realm="{baseURL}/v2/token",service="arka",scope="{scope}"
//
// When scope is empty, the scope parameter is omitted.
func BuildBearerChallenge(baseURL, scope string) string {
	realm := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/v2/token"
	trimmedScope := strings.TrimSpace(scope)
	if trimmedScope == "" {
		return fmt.Sprintf(`Bearer realm="%s",service="%s"`, realm, tokenServiceName)
	}
	return fmt.Sprintf(`Bearer realm="%s",service="%s",scope="%s"`, realm, tokenServiceName, trimmedScope)
}

// WriteTokenResponse writes a standard Docker Registry v2 Bearer token JSON response.
func WriteTokenResponse(w http.ResponseWriter, token string, expiresIn int, issuedAt time.Time) {
	if issuedAt.IsZero() {
		issuedAt = time.Now().UTC()
	}
	payload := TokenResponse{
		Token:       token,
		AccessToken: token,
		ExpiresIn:   expiresIn,
		IssuedAt:    issuedAt.UTC().Format(time.RFC3339),
	}
	body, _ := json.Marshal(payload)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func buildRepositoryScope(repoName, imageName, action string) string {
	repoName = strings.TrimSpace(repoName)
	imageName = strings.TrimSpace(imageName)
	action = strings.TrimSpace(action)
	if repoName == "" || imageName == "" || action == "" {
		return ""
	}
	return fmt.Sprintf("repository:%s/%s:%s", repoName, imageName, action)
}
