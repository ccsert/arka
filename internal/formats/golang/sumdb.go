package golang

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var sumDBHost = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
var sumDBLookup = regexp.MustCompile(`^lookup/[a-z0-9!._~+/-]+@v[a-z0-9!._~+-]+$`)
var sumDBTile = regexp.MustCompile(`^tile/[1-9][0-9]*/(0|[1-9][0-9]*|data)/(x[0-9]{3}/)*[0-9]{3}(\.p/[1-9][0-9]*)?$`)

// The checksum client verifies the signed responses itself. Only forward known
// protocol paths to the configured module proxy, never to a caller-selected host.
func parseSumDBRoute(path string) (parsedGoPath, bool) {
	tail, ok := strings.CutPrefix(path, "sumdb/")
	host, endpoint, hasEndpoint := strings.Cut(tail, "/")
	if !ok || !hasEndpoint || !sumDBHost.MatchString(host) {
		return parsedGoPath{}, false
	}
	switch {
	case endpoint == "supported", endpoint == "latest", sumDBLookup.MatchString(endpoint), sumDBTile.MatchString(endpoint):
		return parsedGoPath{kind: routeSumDB, cleanPath: path}, true
	default:
		return parsedGoPath{}, false
	}
}

func (d *Driver) serveSumDB(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, path string) {
	members := []domain.Repository{req.Repository}
	if req.Repository.Type == domain.RepoTypeGroup {
		resolved, err := rt.ResolveGroupMembers(r.Context(), req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		members = resolved
	}
	for _, repo := range members {
		if repo.Type != domain.RepoTypeProxy {
			continue
		}
		_, found, err := spi.ResolveProxyAsset(r.Context(), rt, repo, path, spi.ProxyCacheOptions{
			Mutable: strings.HasSuffix(path, "/latest"), ContentType: "application/octet-stream", MaxBytes: 4 << 20,
		})
		if err != nil {
			writeError(w, err)
			return
		}
		if found {
			d.serveLocal(w, r, repo, path, rt)
			return
		}
	}
	http.Error(w, "go checksum database response not found", http.StatusNotFound)
}
