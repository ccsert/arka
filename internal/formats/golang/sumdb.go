package golang

import (
	"crypto/sha256"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const sumDBContentType = "application/octet-stream"
const maxSumDBBytes = 4 << 20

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
			Mutable: strings.HasSuffix(path, "/latest"), ContentType: sumDBContentType, MaxBytes: maxSumDBBytes,
		})
		if domain.IsCode(err, domain.ErrCodeUpstreamError) && core.PolicyFor(rt, repo).OutboundBlocked {
			data, prefixErr := cachedHashTilePrefix(r, rt, repo, path)
			if prefixErr != nil {
				writeError(w, prefixErr)
				return
			}
			if data != nil {
				spi.NewMetadataFile(data).Serve(w, r, sumDBContentType)
				return
			}
		}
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

// Lookup responses can contain different signed tree heads. A fresh client may
// consequently ask for a partial hash tile width that another client never
// read, although the same append-only tile was cached at a greater width.
func cachedHashTilePrefix(r *http.Request, rt spi.Runtime, repo domain.Repository, path string) ([]byte, error) {
	_, coordinate, tile := strings.Cut(path, "/tile/")
	height, levelAndNumber, _ := strings.Cut(coordinate, "/")
	level, _, _ := strings.Cut(levelAndNumber, "/")
	fullPath, widthText, partial := strings.Cut(path, ".p/")
	if !tile || !partial || level == "data" {
		return nil, nil // A data tile consists of variable-width records.
	}
	h, heightErr := strconv.Atoi(height)
	width, widthErr := strconv.Atoi(widthText)
	if heightErr != nil || widthErr != nil || h < 1 || h > 30 ||
		width < 1 || width >= 1<<h || width > maxSumDBBytes/sha256.Size {
		return nil, nil
	}
	ctx := r.Context()
	assets, err := rt.ListAssets(ctx, repo.ID, fullPath, 256)
	if err != nil {
		return nil, err
	}
	var best domain.Asset
	bestWidth := width
	for _, asset := range assets {
		candidateWidth := 1 << h
		if asset.Path != fullPath {
			suffix, partial := strings.CutPrefix(asset.Path, fullPath+".p/")
			if !partial {
				continue
			}
			var parseErr error
			candidateWidth, parseErr = strconv.Atoi(suffix)
			if parseErr != nil || candidateWidth >= 1<<h {
				continue
			}
		}
		if candidateWidth > bestWidth && asset.SizeBytes == int64(candidateWidth)*sha256.Size {
			best, bestWidth = asset, candidateWidth
		}
	}
	if best.Path == "" {
		return nil, nil
	}
	// Count a cache lookup and independently check access to the source tile.
	_, found, err := spi.ResolveProxyAsset(ctx, rt, repo, best.Path, spi.ProxyCacheOptions{})
	if !found || err != nil {
		return nil, err
	}
	_, body, err := rt.GetAsset(ctx, repo, best.Path)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	prefix := make([]byte, width*sha256.Size)
	if _, err := io.ReadFull(body, prefix); err != nil {
		return nil, domain.StorageError("read cached checksum tile prefix", err)
	}
	return prefix, nil
}
