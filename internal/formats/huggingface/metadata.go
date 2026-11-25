package huggingface

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const maxMetadataBytes = 32 << 20

type sibling struct {
	Filename string   `json:"rfilename"`
	Size     int64    `json:"size"`
	BlobID   string   `json:"blobId,omitempty"`
	LFS      *fileLFS `json:"lfs,omitempty"`
}

type fileLFS struct {
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	PointerSize int64  `json:"pointerSize"`
}

type modelInfo struct {
	ID           string       `json:"id"`
	ModelID      string       `json:"modelId"`
	SHA          string       `json:"sha"`
	LastModified hubTimestamp `json:"lastModified"`
	Private      bool         `json:"private"`
	Siblings     []sibling    `json:"siblings"`
}

type hubTimestamp struct{ time.Time }

func (t hubTimestamp) MarshalJSON() ([]byte, error) {
	if t.IsZero() {
		return []byte("null"), nil
	}
	return json.Marshal(t.UTC().Format("2006-01-02T15:04:05.000Z"))
}

type treeEntry struct {
	Type string   `json:"type"`
	Path string   `json:"path"`
	Size int64    `json:"size"`
	OID  string   `json:"oid"`
	LFS  *treeLFS `json:"lfs,omitempty"`
}

type treeLFS struct {
	OID         string `json:"oid"`
	Size        int64  `json:"size"`
	PointerSize int64  `json:"pointerSize"`
}

type modelRoute struct {
	id, revision, subpath string
	tree                  bool
}

func parseModelRoute(parts []string) (modelRoute, bool) {
	for n := 1; n <= 2 && n <= len(parts); n++ {
		route := modelRoute{id: strings.Join(parts[:n], "/"), revision: "main"}
		if !validModelID(route.id) {
			continue
		}
		switch {
		case len(parts) == n:
			return route, true
		case len(parts) == n+2 && parts[n] == "revision":
			route.revision = parts[n+1]
			return route, true
		case len(parts) >= n+2 && parts[n] == "tree":
			route.revision, route.tree = parts[n+1], true
			route.subpath = strings.Join(parts[n+2:], "/")
			return route, true
		}
	}
	return modelRoute{}, false
}

func serveAPI(w http.ResponseWriter, r *http.Request, rt spi.Runtime, req spi.ProtocolRequest, parts []string) error {
	if req.RelPath == "api/whoami-v2" {
		return writeJSON(w, r, map[string]any{"type": "user", "name": req.Principal.Username,
			"auth": map[string]string{"type": "access_token"}})
	}
	if len(parts) < 2 || parts[1] != "models" {
		return domain.NotFound("Hugging Face API route not found")
	}
	repos, err := members(r.Context(), rt, req)
	if err != nil {
		return err
	}
	if len(parts) == 2 {
		return listModels(w, r, rt, repos)
	}
	route, ok := parseModelRoute(parts[2:])
	if !ok {
		return domain.NotFound("Hugging Face model API route not found")
	}
	if route.tree {
		return serveTree(w, r, rt, repos, route, req.RelPath)
	}
	return serveModelInfo(w, r, rt, repos, route, req.RelPath, req.Repository.Type == domain.RepoTypeGroup)
}

func writeJSON(w http.ResponseWriter, r *http.Request, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	serveBytes(w, r, "application/json", raw)
	return nil
}

func modelAssets(ctx context.Context, rt spi.Runtime, repo domain.Repository, id, revision string) ([]domain.Asset, error) {
	prefix := "models/"
	if id != "" {
		prefix += id + "/resolve/"
		if revision != "" {
			prefix += revision + "/"
		}
	}
	var assets []domain.Asset
	err := spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(asset domain.Asset) error {
		if strings.HasPrefix(asset.Path, prefix) {
			assets = append(assets, asset)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return assets, nil
}

func buildModels(assets []domain.Asset, repo domain.Repository, revision string) map[string]modelInfo {
	out := make(map[string]modelInfo)
	for _, asset := range assets {
		f, ok := parseRepositoryFile(strings.Split(strings.TrimPrefix(asset.Path, "models/"), "/"))
		if !ok || (revision != "" && f.revision != revision) {
			continue
		}
		info, exists := out[f.id]
		if !exists || (info.SHA != "main" && f.revision == "main") {
			info = modelInfo{ID: f.id, ModelID: f.id, SHA: f.revision, Private: !repo.AnonymousRead}
		}
		if info.SHA != f.revision {
			continue
		}
		child := sibling{Filename: f.name, Size: asset.SizeBytes, BlobID: asset.SHA256}
		if isWeight(f.name) {
			child.LFS = &fileLFS{SHA256: asset.SHA256, Size: asset.SizeBytes}
		}
		info.Siblings = append(info.Siblings, child)
		if asset.UpdatedAt.After(info.LastModified.Time) {
			info.LastModified = hubTimestamp{asset.UpdatedAt}
		}
		out[f.id] = info
	}
	return out
}

func mergeInfo(current, next modelInfo) modelInfo {
	if current.ID == "" {
		current = next
		current.Siblings = nil
	}
	byName := make(map[string]sibling)
	for _, files := range [][]sibling{current.Siblings, next.Siblings} {
		for _, file := range files {
			if _, ok := byName[file.Filename]; !ok {
				byName[file.Filename] = file
			}
		}
	}
	current.Siblings = make([]sibling, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		current.Siblings = append(current.Siblings, byName[name])
	}
	if next.LastModified.After(current.LastModified.Time) {
		current.LastModified = next.LastModified
	}
	return current
}

func listModels(w http.ResponseWriter, r *http.Request, rt spi.Runtime, repos []domain.Repository) error {
	rawSearch := strings.TrimSpace(r.URL.Query().Get("search"))
	search := strings.ToLower(rawSearch)
	found := make(map[string]modelInfo)
	for _, repo := range repos {
		assets, err := modelAssets(r.Context(), rt, repo, "", "")
		if err != nil {
			return err
		}
		for id, info := range buildModels(assets, repo, "") {
			found[id] = mergeInfo(found[id], info)
		}
		if repo.Type == domain.RepoTypeProxy {
			// Forward and cache live upstream model listing / search queries so cold proxies work immediately.
			cachePath := "api/models/_list"
			upstreamQuery := ""
			if rawSearch != "" {
				cachePath = "api/models/_search/" + url.PathEscape(search)
				upstreamQuery = "search=" + url.QueryEscape(rawSearch)
			}
			upstreamPath := "api/models"
			if upstreamQuery != "" {
				upstreamPath += "?" + upstreamQuery
			}
			if raw, err := spi.ReadProxyAsset(r.Context(), rt, repo, cachePath, spi.ProxyCacheOptions{
				Mutable: true, ContentType: "application/json", MaxBytes: maxMetadataBytes, UpstreamPaths: []string{upstreamPath},
			}); err == nil {
				var upstreamList []modelInfo
				if json.Unmarshal(raw, &upstreamList) == nil {
					for _, info := range upstreamList {
						id := info.ID
						if id == "" {
							id = info.ModelID
						}
						if validModelID(id) {
							info.ID, info.ModelID = id, id
							found[id] = mergeInfo(found[id], info)
						}
					}
				}
			}

			err := spi.WalkRepositoryAssets(r.Context(), rt, repo.ID, "api/models/", func(asset domain.Asset) error {
				p, ok := strings.CutPrefix(asset.Path, "api/models/")
				if !ok || strings.HasPrefix(p, "_list") || strings.HasPrefix(p, "_search/") {
					return nil
				}
				route, ok := parseModelRoute(strings.Split(p, "/"))
				if !ok || route.tree || route.revision != "main" {
					return nil
				}
				id := route.id
				raw, err := readCachedMetadata(r.Context(), rt, repo, asset.Path)
				if domain.IsCode(err, domain.ErrCodeNotFound) {
					return nil
				}
				if err != nil {
					return err
				}
				var info modelInfo
				if json.Unmarshal(raw, &info) == nil {
					info.ID, info.ModelID = id, id
					found[id] = mergeInfo(found[id], info)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	models := make([]modelInfo, 0, len(found))
	for _, id := range slices.Sorted(maps.Keys(found)) {
		if strings.Contains(strings.ToLower(id), search) {
			models = append(models, found[id])
		}
	}
	return writeJSON(w, r, models)
}

func serveModelInfo(w http.ResponseWriter, r *http.Request, rt spi.Runtime, repos []domain.Repository, route modelRoute, requestPath string, group bool) error {
	ctx := r.Context()
	var info modelInfo
	for _, repo := range repos {
		if repo.Type == domain.RepoTypeProxy {
			raw, err := proxyMetadata(ctx, rt, repo, requestPath, "")
			if err == nil {
				var upstream modelInfo
				if err := json.Unmarshal(raw, &upstream); err != nil {
					return domain.UpstreamError("invalid Hugging Face model metadata", err)
				}
				upstream.ID, upstream.ModelID = route.id, route.id
				info = mergeInfo(info, upstream)
				continue
			}
			if !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
		}
		assets, err := modelAssets(ctx, rt, repo, route.id, route.revision)
		if err != nil {
			return err
		}
		if local, ok := buildModels(assets, repo, route.revision)[route.id]; ok {
			info = mergeInfo(info, local)
		}
	}
	if info.ID == "" {
		return domain.NotFound("Hugging Face model not found")
	}
	if group {
		// A commit from one member cannot identify the union of their files.
		info.SHA = route.revision
	}
	return writeJSON(w, r, info)
}

func serveTree(w http.ResponseWriter, r *http.Request, rt spi.Runtime, repos []domain.Repository, route modelRoute, requestPath string) error {
	ctx := r.Context()
	entries := make(map[string]treeEntry)
	prefix := route.subpath
	if prefix != "" {
		prefix += "/"
	}
	for _, repo := range repos {
		var files []treeEntry
		if repo.Type == domain.RepoTypeProxy {
			raw, err := proxyMetadata(ctx, rt, repo, requestPath, "recursive=true")
			if err == nil {
				if err := json.Unmarshal(raw, &files); err != nil {
					return domain.UpstreamError("invalid Hugging Face tree metadata", err)
				}
			} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
		}
		if files == nil {
			assets, err := modelAssets(ctx, rt, repo, route.id, route.revision)
			if err != nil {
				return err
			}
			for _, f := range buildModels(assets, repo, route.revision)[route.id].Siblings {
				entry := treeEntry{Type: "file", Path: f.Filename, Size: f.Size, OID: f.BlobID}
				if f.LFS != nil {
					entry.LFS = &treeLFS{OID: f.LFS.SHA256, Size: f.LFS.Size}
				}
				files = append(files, entry)
			}
		}
		for _, file := range files {
			if file.Type == "file" && strings.HasPrefix(file.Path, prefix) {
				if _, exists := entries[file.Path]; !exists {
					entries[file.Path] = file
				}
			}
		}
	}
	if len(entries) == 0 {
		return domain.NotFound("Hugging Face model tree not found")
	}
	out := make([]treeEntry, 0, len(entries))
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		out = append(out, entries[name])
	}
	return writeJSON(w, r, out)
}

func proxyMetadata(ctx context.Context, rt spi.Runtime, repo domain.Repository, path, query string) ([]byte, error) {
	upstream := escapedPath(path)
	if query != "" {
		upstream += "?" + query
	}
	return spi.ReadProxyAsset(ctx, rt, repo, path, spi.ProxyCacheOptions{
		Mutable: true, ContentType: "application/json", MaxBytes: maxMetadataBytes, UpstreamPaths: []string{upstream},
	})
}

func readCachedMetadata(ctx context.Context, rt spi.Runtime, repo domain.Repository, path string) ([]byte, error) {
	_, body, err := rt.GetAsset(ctx, repo, path)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(http.MaxBytesReader(nil, body, maxMetadataBytes))
}
