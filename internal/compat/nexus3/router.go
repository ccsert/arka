package nexus3

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
)

const Prefix = "/service/rest/v1/"

type Route struct {
	Method, Path string
}

type endpoint struct {
	method, path string
	handle       func(*adapter, http.ResponseWriter, *http.Request, string) error
}

var endpoints = [...]endpoint{
	{http.MethodGet, "status", (*adapter).status},
	{http.MethodGet, "repositories", (*adapter).repositories},
	{http.MethodGet, "components", (*adapter).components},
	{http.MethodGet, "components/{id}", (*adapter).component},
	{http.MethodPost, "components", (*adapter).upload},
	{http.MethodDelete, "components/{id}", (*adapter).deleteComponent},
	{http.MethodGet, "assets", (*adapter).assets},
	{http.MethodGet, "assets/{id}", (*adapter).asset},
	{http.MethodDelete, "assets/{id}", (*adapter).deleteAsset},
	{http.MethodGet, "search", (*adapter).search},
	{http.MethodGet, "search/assets", (*adapter).searchAssets},
	{http.MethodGet, "search/assets/download", (*adapter).download},
}

func Routes() []Route {
	routes := make([]Route, len(endpoints))
	for i, e := range endpoints {
		routes[i] = Route{e.method, Prefix + e.path}
	}
	return routes
}

type adapter struct {
	kernel    *core.Kernel
	cursorKey [32]byte
	maxBody   int64
	now       func() time.Time
}

func New(kernel *core.Kernel, signingKey string, maxBody int64) http.Handler {
	return &adapter{kernel: kernel, cursorKey: sha256.Sum256([]byte("arka/nexus3/cursor/v1\x00" + signingKey)), maxBody: maxBody, now: time.Now}
}

func (a *adapter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path, ok := strings.CutPrefix(r.URL.Path, Prefix)
	if !ok {
		http.NotFound(w, r)
		return
	}
	for _, e := range endpoints {
		if r.Method != e.method {
			continue
		}
		id := ""
		if prefix, dynamic := strings.CutSuffix(e.path, "{id}"); dynamic {
			id, ok = strings.CutPrefix(path, prefix)
			if !ok || id == "" || strings.Contains(id, "/") {
				continue
			}
		} else if e.path != path {
			continue
		}
		w.Header().Set("Cache-Control", "no-store")
		if err := e.handle(a, w, r, id); err != nil {
			writeError(w, err)
		}
		return
	}
	http.NotFound(w, r)
}

func (a *adapter) status(w http.ResponseWriter, r *http.Request, _ string) error {
	if err := a.kernel.CheckCatalogHealth(r.Context()); err != nil {
		return err
	}
	w.WriteHeader(http.StatusOK)
	return nil
}

func (a *adapter) repositories(w http.ResponseWriter, r *http.Request, _ string) error {
	repos, err := a.kernel.ListRepositories(r.Context(), auth.PrincipalFrom(r.Context()), "", "")
	if err != nil {
		return err
	}
	items := make([]repository, 0, len(repos))
	for _, repo := range repos {
		items = append(items, repository{
			Name: repo.Name, Format: wireFormat(repo.Format), Type: string(repo.Type),
			URL: a.kernel.BaseURL() + "/repository/" + repo.Name,
		})
	}
	writeJSON(w, items)
	return nil
}

func writeError(w http.ResponseWriter, err error) {
	code, message := http.StatusInternalServerError, "internal server error"
	if problem, ok := domain.AsError(err); ok {
		code, message = problem.Status, problem.Message
	}
	if code == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode([]struct {
		Message string `json:"message"`
	}{{message}})
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}
