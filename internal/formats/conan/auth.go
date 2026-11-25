package conan

import (
	"net/http"
	"strconv"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func serveCredentials(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, kind routeKind) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !req.Principal.Authenticated {
		w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
		writeError(w, err)
		return
	}
	if kind == routeCheckCredentials {
		w.WriteHeader(http.StatusOK)
		return
	}
	if _, _, ok := r.BasicAuth(); !ok {
		w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		http.Error(w, "basic authentication required", http.StatusUnauthorized)
		return
	}
	issuer, ok := rt.(spi.ProtocolSessionIssuer)
	if !ok {
		writeError(w, domain.InvalidState("protocol session issuance unavailable"))
		return
	}
	token, err := issuer.IssueProtocolSession(r.Context(), req.Principal)
	if err != nil {
		writeError(w, err)
		return
	}
	body := []byte(token)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}
