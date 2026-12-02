package protocol

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// HasDistributionPullBearer keeps the Distribution-only credential out of the
// session authenticator. The data-plane router validates its scope before dispatch.
func HasDistributionPullBearer(r *http.Request) bool {
	path := r.URL.Path
	return distributionPullBearer(r) != "" &&
		(path == "/v2" || strings.HasPrefix(path, "/v2/") || strings.HasPrefix(path, "/repository/"))
}

func distributionPullBearer(r *http.Request) string {
	raw, bearer := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	if raw = strings.TrimSpace(raw); bearer && auth.IsDistributionPullToken(raw) {
		return raw
	}
	return ""
}

func (rt *Router) allowDistributionPull(r *http.Request, token, origin string, repo domain.Repository, resource spi.DistributionResource) bool {
	if token == "" {
		return true
	}
	return distributionRead(r.Method) && !resource.Upload && resource.Image != "" &&
		rt.kernel.Auth().AllowsDistributionPull(token, auth.DistributionPullScope{
			RepositoryID: repo.ID,
			Image:        resource.Image,
			Origin:       origin,
		})
}

func writeDistributionUnauthorized(w http.ResponseWriter, challenge string) {
	if challenge != "" {
		w.Header().Set("WWW-Authenticate", challenge)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"errors":[{"code":"UNAUTHORIZED","message":"authentication required"}]}`))
}

func (rt *Router) serveDistributionToken(w http.ResponseWriter, r *http.Request, entry distributionEntry) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	principal := auth.PrincipalFrom(r.Context())
	now := time.Now().UTC().Truncate(time.Second)
	var token string
	var expires time.Time
	var err error
	if principal.Authenticated {
		if principal.WorkloadTokenExpiresAt != nil {
			token, expiresIn, ok := workloadDistributionCredential(r, principal)
			if !ok {
				writeDistributionUnauthorized(w, `Basic realm="Arka"`)
				return
			}
			writeDistributionToken(w, token, expiresIn, now)
			return
		}
		if principal.APITokenPermission != "" || !principal.PublishRepoID.IsZero() {
			writeDistributionUnauthorized(w, `Basic realm="Arka"`)
			return
		}
		user, lookupErr := rt.kernel.Store().GetUser(r.Context(), principal.UserID)
		if lookupErr != nil || user.Disabled {
			writeDistributionUnauthorized(w, `Basic realm="Arka"`)
			return
		}
		token, expires, err = rt.kernel.Auth().IssueSessionToken(user)
	} else {
		scope, ok := rt.anonymousDistributionScope(r, entry)
		if !ok {
			writeDistributionUnauthorized(w, `Basic realm="Arka"`)
			return
		}
		token, err = rt.kernel.Auth().IssueDistributionPullToken(scope, now)
		expires = now.Add(auth.DistributionPullTokenTTL)
	}
	if err != nil {
		http.Error(w, "failed to issue token", http.StatusInternalServerError)
		return
	}
	writeDistributionToken(w, token, max(60, int(expires.Sub(now).Seconds())), now)
}

func writeDistributionToken(w http.ResponseWriter, token string, expiresIn int, issuedAt time.Time) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		IssuedAt    string `json:"issued_at"`
	}{token, token, expiresIn, issuedAt.Format(time.RFC3339)})
}

// Reuse the authenticated credential so OCI clients preserve its live
// revocation, RBAC and scope checks on each artifact request.
func workloadDistributionCredential(r *http.Request, p domain.Principal) (string, int, bool) {
	remaining := int(time.Until(*p.WorkloadTokenExpiresAt).Seconds())
	if remaining <= 0 || r.ParseForm() != nil {
		return "", 0, false
	}
	for _, scope := range r.Form["scope"] {
		kind, target, _ := strings.Cut(scope, ":")
		name, actions, ok := strings.Cut(target, ":")
		if !ok || kind != "repository" || name == "" {
			return "", 0, false
		}
		for action := range strings.SplitSeq(actions, ",") {
			if action != "pull" && (action != "push" || !auth.APITokenAllows(p, domain.PermWrite)) {
				return "", 0, false
			}
		}
	}
	raw, bearer := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	if !bearer {
		_, raw, _ = r.BasicAuth()
	}
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "arkat_") {
		return "", 0, false
	}
	return raw, remaining, true
}

func (rt *Router) anonymousDistributionScope(r *http.Request, entry distributionEntry) (auth.DistributionPullScope, bool) {
	var none auth.DistributionPullScope
	if r.Header.Get("Authorization") != "" || r.ParseForm() != nil {
		return none, false
	}
	form := r.Form
	if service := form["service"]; len(service) != 0 && (len(service) != 1 || service[0] != "arka") {
		return none, false
	}
	if form.Has("grant_type") || form.Has("username") || form.Has("password") || form.Has("refresh_token") {
		return none, false
	}
	scopes := form["scope"]
	if len(scopes) != 1 {
		return none, false
	}
	name, repository := strings.CutPrefix(scopes[0], "repository:")
	name, pull := strings.CutSuffix(name, ":pull")
	if !repository || !pull || name == "" {
		return none, false
	}
	repoName, image := entry.route.ReadRepository, name
	if !entry.mapped {
		repoName, image, _ = strings.Cut(name, "/")
	}

	ctx := r.Context()
	repo, driver, err := rt.distributionRepository(ctx, repoName)
	if err != nil || !repo.AnonymousRead {
		return none, false
	}
	// Use the same image grammar as a real pull, including nested image names.
	resource, err := driver.V2Resource(image + "/manifests/latest")
	if image == "" || err != nil || resource.Image != image || resource.Upload ||
		rt.kernel.Auth().AuthorizeRepositoryScope(ctx, domain.AnonymousPrincipal(), repo, domain.PermRead, auth.ResourceScope{Name: image}) != nil {
		return none, false
	}
	return auth.DistributionPullScope{RepositoryID: repo.ID, Image: image, Origin: entry.origin}, true
}
