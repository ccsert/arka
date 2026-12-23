package npm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (d *Driver) servePackumentRead(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, pkg string, rt spi.Runtime) {
	w.Header().Add("Vary", "Accept")
	file, err := d.packument(r.Context(), req, pkg, rt)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	media := "application/json"
	if acceptsInstallMetadata(r.Header.Values("Accept")) {
		file, err = d.cache.File(r.Context(), "install-v1:"+file.ETag, func() ([]byte, error) {
			return abbreviatePackument(file.Data)
		})
		if err != nil {
			writeDomainError(w, err)
			return
		}
		media = installMetadataType
	}
	file.Serve(w, r, media)
}

func (d *Driver) packument(ctx context.Context, req spi.ProtocolRequest, pkg string, rt spi.Runtime) (spi.MetadataFile, error) {
	if req.Repository.Type == domain.RepoTypeHosted {
		var err error
		ctx, req, err = spi.BeginMetadataCatalog(ctx, rt, req)
		if err != nil {
			return spi.MetadataFile{}, err
		}
	}
	members, err := spi.MetadataMembers(ctx, rt, req)
	if err != nil {
		return spi.MetadataFile{}, err
	}
	rev := spi.NewMetadataRevision(req.Repository, "packument")
	rev.Add(pkg, req.BaseURL)
	type source struct {
		repo       domain.Repository
		asset      domain.Asset
		fullHosted bool
		allowed    map[string]bool
		raw        []byte
	}
	var sources []source
	var withheld error
	for _, m := range members {
		rev.Repository(m.Repository)
		key := packumentKey(rt, m.Repository, pkg)
		inputCtx := core.WithProxyResourcePath(ctx, key, pkg)
		if core.ReleaseWindow(rt, m.Repository).Minutes != 0 {
			inputCtx = core.ReleaseEvidenceContext(inputCtx)
		}
		asset, err := m.Lookup(inputCtx, rt, key, proxyPackumentOptions(rt, pkg))
		if err != nil {
			if domain.IsCode(err, domain.ErrCodeNotFound) || req.Repository.Type == domain.RepoTypeGroup && domain.IsCode(err, domain.ErrCodeForbidden) {
				continue
			}
			return spi.MetadataFile{}, err
		}
		rev.Asset(asset)
		src := source{repo: m.Repository, asset: asset}
		src.fullHosted = m.Full && m.Repository.Type == domain.RepoTypeHosted
		if src.fullHosted || !m.Full {
			if src.fullHosted {
				rev.Add("hosted-inventory")
			}
			// A packument is one stored asset but can advertise differently authorized tarballs.
			rev.Add("scoped-tarballs")
			src.allowed, src.raw, err = d.visibleTarballs(inputCtx, rt, m, pkg, asset, rev)
			if err != nil {
				return spi.MetadataFile{}, err
			}
		}
		if age := core.ReleaseWindow(rt, m.Repository); age.Minutes != 0 {
			if src.raw == nil {
				src.raw, err = spi.ReadMetadataInput(inputCtx, rt, m.Repository, asset, maxStoredPackumentBytes)
				if err != nil {
					return spi.MetadataFile{}, err
				}
			}
			src.raw, err = filterReleases(src.raw, pkg, age)
			if err != nil {
				if req.Repository.Type == domain.RepoTypeGroup && domain.IsCode(err, domain.ErrCodeQuarantined) {
					withheld = err
					continue
				}
				return spi.MetadataFile{}, err
			}
			rev.Add(fmt.Sprintf("%x", sha256.Sum256(src.raw)))
		}
		sources = append(sources, src)
	}
	if len(sources) == 0 && withheld != nil {
		return spi.MetadataFile{}, withheld
	}
	if len(sources) == 0 {
		return spi.MetadataFile{}, domain.NotFound("Not found")
	}
	file, err := d.cache.File(ctx, rev.Key(), func() ([]byte, error) {
		var merged map[string]json.RawMessage
		for _, src := range sources {
			raw := src.raw
			if raw == nil {
				var err error
				inputCtx := core.WithProxyResourcePath(ctx, src.asset.Path, pkg)
				raw, err = spi.ReadMetadataInput(inputCtx, rt, src.repo, src.asset, maxStoredPackumentBytes)
				if err != nil {
					return nil, err
				}
			}
			if src.repo.Type == domain.RepoTypeProxy {
				if req.Repository.Type != domain.RepoTypeGroup && src.allowed == nil {
					return rewritePackumentTarballs(raw, req.BaseURL, req.Repository.Name, pkg, true)
				}
				rewritten, err := rewritePackumentTarballs(raw, req.BaseURL, req.Repository.Name, pkg, true)
				if err != nil {
					return nil, err
				}
				raw = rewritten
			}
			if req.Repository.Type != domain.RepoTypeGroup && src.allowed == nil {
				return rewritePackumentTarballs(raw, req.BaseURL, req.Repository.Name, pkg, false)
			}
			var doc map[string]json.RawMessage
			if json.Unmarshal(raw, &doc) == nil && doc != nil {
				if src.allowed != nil {
					filtered, err := filterPackument(pkg, doc, src.allowed, src.fullHosted, src.repo)
					if err != nil {
						return nil, err
					}
					if filtered == nil {
						continue
					}
					doc = filtered
				}
				if merged == nil {
					merged = doc
				} else {
					merged = mergePackuments(merged, doc, false)
				}
			}
		}
		if merged == nil {
			return nil, domain.NotFound("Not found")
		}
		raw, err := json.Marshal(merged)
		if err != nil {
			return nil, err
		}
		return rewritePackumentTarballs(raw, req.BaseURL, req.Repository.Name, pkg, false)
	})
	if err == nil {
		err = spi.CheckMetadataCatalog(ctx)
	}
	return file, err
}

// Search only visits locally listed metadata and applies the packument view for
// this member. It does not fetch a new packument from an upstream registry.
func (d *Driver) searchPackument(ctx context.Context, req spi.ProtocolRequest, rt spi.Runtime, member spi.MetadataMember, pkg string, asset domain.Asset) ([]byte, error) {
	repo := member.Repository
	ctx = spi.WithoutRoutingQuery(ctx, rt)
	ctx = spi.ProtocolAssetContext(ctx, rt, repo, asset.Path)
	ctx = core.WithProxyResourcePath(ctx, asset.Path, pkg)
	if err := rt.Authorize(ctx, req.Principal, repo, domain.PermRead); err != nil {
		return nil, err
	}
	if req.Repository.Type == domain.RepoTypeGroup {
		groupCtx := spi.ProtocolAssetContext(ctx, rt, req.Repository, asset.Path)
		if err := rt.Authorize(groupCtx, req.Principal, req.Repository, domain.PermRead); err != nil {
			return nil, err
		}
	}

	var raw []byte
	var allowed map[string]bool
	var err error
	age := core.ReleaseWindow(rt, repo)
	if age.Minutes != 0 {
		ctx = core.ReleaseEvidenceContext(ctx)
	}
	// Hosted archives can be removed independently of their version manifest.
	// Proxy routing rules can restrict a tarball even for a full repository reader.
	if !member.Full || repo.Type == domain.RepoTypeProxy || repo.Type == domain.RepoTypeHosted {
		if repo.Type == domain.RepoTypeProxy {
			asset, err = spi.CheckDownloadAllowed(ctx, rt, repo, asset.Path)
			if err != nil {
				return nil, err
			}
		}
		allowed, raw, err = d.visibleTarballs(ctx, rt, member, pkg, asset, spi.NewMetadataRevision(repo, pkg))
		if err != nil {
			return nil, err
		}
	}
	if raw == nil {
		raw, err = readLocalPackument(ctx, repo, asset.Path, rt)
		if err != nil {
			return nil, err
		}
	}
	if age.Minutes != 0 {
		raw, err = filterReleases(raw, pkg, age)
		if err != nil {
			return nil, err
		}
	}
	if allowed == nil {
		return raw, nil
	}
	if repo.Type == domain.RepoTypeProxy {
		raw, err = rewritePackumentTarballs(raw, req.BaseURL, repo.Name, pkg, true)
		if err != nil {
			return nil, err
		}
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return nil, domain.Internal("invalid stored npm search packument", err)
	}
	doc, err = filterPackument(pkg, doc, allowed, member.Full, repo)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, domain.NotFound("no visible npm releases")
	}
	return json.Marshal(doc)
}

func searchAssetInvisible(err error) bool {
	return domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden) ||
		domain.IsCode(err, domain.ErrCodeUnauthorized) || domain.IsCode(err, domain.ErrCodeQuarantined)
}

type proxyTarballs struct {
	raw   []byte
	paths []string
}

func (d *Driver) visibleTarballs(ctx context.Context, rt spi.Runtime, m spi.MetadataMember, pkg string, asset domain.Asset, rev *spi.MetadataRevision) (map[string]bool, []byte, error) {
	allowed := make(map[string]bool)
	if m.Repository.Type != domain.RepoTypeProxy {
		archives, err := m.CatalogInventory(ctx, rt, rev, pkg+"/-/", "npm-archives", nil)
		if err != nil {
			return nil, nil, err
		}
		for _, a := range archives {
			allowed[a.Path] = true
		}
		return allowed, nil, nil
	}
	input := spi.NewMetadataRevision(m.Repository, pkg)
	input.Asset(asset)
	catalog, err := d.proxyPaths.Get(ctx, input.Key(), func() (proxyTarballs, int, error) {
		raw, err := spi.ReadMetadataInput(ctx, rt, m.Repository, asset, maxStoredPackumentBytes)
		if err != nil {
			return proxyTarballs{}, 0, err
		}
		if asset.SizeBytes > 0 && int64(len(raw)) != asset.SizeBytes {
			return proxyTarballs{}, 0, domain.StorageError("incomplete stored npm packument", io.ErrUnexpectedEOF)
		}
		var doc struct {
			Versions map[string]map[string]json.RawMessage
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return proxyTarballs{}, 0, err
		}
		_, name := splitScopeAndName(pkg)
		var paths []string
		size := 0
		for v := range doc.Versions {
			p := pkg + "/-/" + defaultTarballFilename(name, v)
			paths = append(paths, p)
			size += 16 + len(p)
		}
		slices.Sort(paths)
		return proxyTarballs{raw: raw, paths: paths}, size + len(raw), nil
	})
	if err != nil {
		return nil, nil, err
	}
	for _, path := range catalog.paths {
		ok, err := m.ProxyEntryVisible(ctx, rt, path)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			rev.Add("visible", path)
			allowed[path] = true
		}
	}
	return allowed, catalog.raw, nil
}

func localArchive(repo, pkg string, manifest map[string]json.RawMessage) bool {
	dist, ok := parseDistMap(manifest)
	var ref string
	if !ok || len(dist["shasum"]) == 0 && len(dist["integrity"]) == 0 || json.Unmarshal(dist["tarball"], &ref) != nil {
		return false
	}
	u, err := url.Parse(ref)
	return err == nil && strings.Contains(u.Path, "/repository/"+repo+"/"+pkg+"/-/")
}

func filterPackument(pkg string, doc map[string]json.RawMessage, allowed map[string]bool, preservePackageMetadata bool, repo domain.Repository) (map[string]json.RawMessage, error) {
	fullHosted := preservePackageMetadata && repo.Type == domain.RepoTypeHosted
	versions, err := readPackumentMap[map[string]json.RawMessage](doc["versions"])
	if err != nil {
		return nil, domain.Internal("invalid stored npm packument versions", err)
	}
	allVersions := len(versions)
	for version, manifest := range versions {
		if !allowed[packumentTarballPath(pkg, version, manifest)] {
			// Leave unrelated metadata-only imports intact for full readers.
			if fullHosted && !localArchive(repo.Name, pkg, manifest) {
				continue
			}
			delete(versions, version)
		}
	}
	if fullHosted && len(versions) == allVersions {
		return doc, nil
	}
	if len(versions) == 0 {
		return nil, nil
	}
	var tags map[string]string
	_ = json.Unmarshal(doc["dist-tags"], &tags)
	for tag, version := range tags {
		if _, ok := versions[version]; !ok {
			delete(tags, tag)
		}
	}
	if fullHosted {
		var times map[string]json.RawMessage
		if json.Unmarshal(doc["time"], &times) == nil && times != nil {
			for key := range times {
				if key != "created" && key != "modified" && versions[key] == nil {
					delete(times, key)
				}
			}
			doc["time"] = mustMarshalRaw(times)
		}
	} else if !preservePackageMetadata || len(versions) != allVersions {
		doc = map[string]json.RawMessage{"_id": mustMarshalRaw(pkg), "name": mustMarshalRaw(pkg)}
	}
	doc["versions"] = mustMarshalRaw(versions)
	doc["dist-tags"] = mustMarshalRaw(tags)
	return doc, nil
}

func parseDistTagsRoute(segs []string) (pkg, tag string, ok bool) {
	if len(segs) < 4 || segs[0] != "-" || segs[1] != "package" {
		return "", "", false
	}
	if strings.HasPrefix(segs[2], "@") {
		if len(segs) < 5 || len(segs[2]) <= 1 || segs[4] != "dist-tags" {
			return "", "", false
		}
		pkg = segs[2] + "/" + segs[3]
		if len(segs) == 5 {
			return pkg, "", true
		}
		if len(segs) == 6 {
			return pkg, segs[5], true
		}
		return "", "", false
	}
	if segs[3] != "dist-tags" {
		return "", "", false
	}
	pkg = segs[2]
	if len(segs) == 4 {
		return pkg, "", true
	}
	if len(segs) == 5 {
		return pkg, segs[4], true
	}
	return "", "", false
}

func (d *Driver) serveDistTags(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, pkg, tag string, rt spi.Runtime) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			writeDomainError(w, err)
			return
		}
		file, err := d.packument(ctx, req, pkg, rt)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(file.Data, &doc); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "invalid stored packument")
			return
		}
		distTags := make(map[string]string)
		if rawTags, ok := doc["dist-tags"]; ok && len(rawTags) > 0 {
			_ = json.Unmarshal(rawTags, &distTags)
		}
		if tag != "" {
			ver, exists := distTags[tag]
			if !exists {
				writeJSONError(w, http.StatusNotFound, "dist-tag not found")
				return
			}
			body, _ := json.Marshal(ver)
			writeJSONBytes(w, r, body)
			return
		}
		body, _ := json.Marshal(distTags)
		writeJSONBytes(w, r, body)

	case http.MethodPut, http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted {
			writeJSONError(w, http.StatusMethodNotAllowed, "dist-tags changes require a hosted repository")
			return
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeDomainError(w, err)
			return
		}
		var updates map[string]string
		if r.Method == http.MethodPut {
			var err error
			updates, err = readDistTagUpdates(r.Body, tag)
			if err != nil {
				writeDomainError(w, err)
				return
			}
		} else if tag == "" {
			writeJSONError(w, http.StatusBadRequest, "dist-tag name is required for delete")
			return
		}

		var distTags map[string]string
		err := spi.WithRepositoryAssetLock(ctx, rt, req.Repository, pkg+"/packument.json", func(ctx context.Context) error {
			doc, err := d.loadStoredPackument(ctx, req.Repository, pkg, rt)
			if err != nil {
				return err
			}
			versions, _ := readPackumentMap[json.RawMessage](doc["versions"])
			distTags, _ = readPackumentMap[string](doc["dist-tags"])
			if r.Method == http.MethodDelete {
				if tag == "latest" && (len(distTags) > 1 || len(versions) > 0) {
					return domain.InvalidInput("cannot delete latest dist-tag while package versions or other dist-tags exist")
				}
				if _, exists := distTags[tag]; !exists {
					return domain.NotFound("dist-tag not found")
				}
				delete(distTags, tag)
			}
			for name, version := range updates {
				if _, exists := versions[version]; !exists {
					return domain.InvalidInput(fmt.Sprintf("version %q does not exist for package %q", version, pkg))
				}
				distTags[name] = version
			}
			return d.saveUpdatedDistTags(ctx, req.Repository, pkg, doc, distTags, rt)
		})
		if err != nil {
			writeDomainError(w, err)
			return
		}
		respBody, _ := json.Marshal(struct {
			OK       bool              `json:"ok"`
			DistTags map[string]string `json:"dist-tags"`
		}{OK: true, DistTags: distTags})
		writeJSONBytes(w, r, respBody)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func readDistTagUpdates(body io.ReadCloser, tag string) (map[string]string, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, body, 1<<20))
	if err != nil {
		return nil, domain.InvalidInput("failed to read dist-tag body")
	}
	if tag != "" {
		version, err := parseDistTagVersionBody(raw)
		if err != nil || version == "" {
			return nil, domain.InvalidInput("invalid version in dist-tag request")
		}
		return map[string]string{tag: version}, nil
	}
	var incoming map[string]string
	if err := json.Unmarshal(raw, &incoming); err != nil || len(incoming) == 0 {
		return nil, domain.InvalidInput("invalid dist-tags map payload")
	}
	updates := make(map[string]string, len(incoming))
	for name, version := range incoming {
		name, version = strings.TrimSpace(name), strings.TrimSpace(version)
		if name == "" || version == "" {
			return nil, domain.InvalidInput("dist-tag name and version cannot be empty")
		}
		if _, duplicate := updates[name]; duplicate {
			return nil, domain.InvalidInput("duplicate dist-tag name")
		}
		updates[name] = version
	}
	return updates, nil
}

func parseDistTagVersionBody(raw []byte) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", domain.InvalidInput("empty dist-tag version")
	}
	if trimmed[0] == '"' {
		var ver string
		if err := json.Unmarshal(trimmed, &ver); err != nil {
			return "", err
		}
		return strings.TrimSpace(ver), nil
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		return "", domain.InvalidInput("expected JSON string version")
	}
	return strings.TrimSpace(string(trimmed)), nil
}

func (d *Driver) saveUpdatedDistTags(ctx context.Context, repo domain.Repository, pkg string, doc map[string]json.RawMessage, distTags map[string]string, rt spi.Runtime) error {
	doc["dist-tags"] = mustMarshalRaw(distTags)
	timeMap, _ := readPackumentMap[string](doc["time"])
	timeMap["modified"] = time.Now().UTC().Format(time.RFC3339Nano)
	doc["time"] = mustMarshalRaw(timeMap)

	updatedBytes, err := encodeStoredPackument(doc)
	if err != nil {
		return err
	}
	_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:  repo,
		RelPath:     pkg + "/packument.json",
		ContentType: "application/json",
		Body:        bytes.NewReader(updatedBytes),
	})
	return err
}

const maxStoredPackumentBytes = 64 << 20

func readLocalPackument(ctx context.Context, repo domain.Repository, assetPath string, rt spi.Runtime) ([]byte, error) {
	asset, rc, err := rt.GetAsset(ctx, repo, assetPath)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxStoredPackumentBytes+1))
	if err != nil {
		return nil, domain.StorageError("read stored npm packument", err)
	}
	if len(raw) > maxStoredPackumentBytes {
		return nil, domain.Internal("stored npm packument exceeds 64 MiB", nil)
	}
	if asset.SizeBytes > 0 && int64(len(raw)) != asset.SizeBytes {
		return nil, domain.StorageError("incomplete stored npm packument", io.ErrUnexpectedEOF)
	}
	return raw, nil
}

func (d *Driver) loadStoredPackument(ctx context.Context, repo domain.Repository, pkg string, rt spi.Runtime) (map[string]json.RawMessage, error) {
	raw, err := readLocalPackument(ctx, repo, pkg+"/packument.json", rt)
	if err != nil {
		return nil, err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return nil, domain.Internal("invalid stored npm packument", err)
	}
	if _, err := readPackumentMap[json.RawMessage](doc["versions"]); err != nil {
		return nil, domain.Internal("invalid stored npm packument versions", err)
	}
	for _, field := range []string{"dist-tags", "time"} {
		if _, err := readPackumentMap[string](doc[field]); err != nil {
			return nil, domain.Internal("invalid stored npm packument "+field, err)
		}
	}
	return doc, nil
}

func readPackumentMap[T any](raw json.RawMessage) (map[string]T, error) {
	var fields map[string]T
	var err error
	if len(raw) > 0 {
		err = json.Unmarshal(raw, &fields)
	}
	if fields == nil {
		fields = make(map[string]T)
	}
	return fields, err
}

func encodeStoredPackument(doc map[string]json.RawMessage) ([]byte, error) {
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, domain.Internal("serialize npm packument", err)
	}
	if len(raw) > maxStoredPackumentBytes {
		return nil, domain.InvalidInput("npm packument exceeds 64 MiB")
	}
	return raw, nil
}

func isPackumentVersion(raw json.RawMessage) bool {
	return len(raw) > 0 && raw[0] == '{'
}

// Prefer the exact stored hosted path for legacy scoped tarballs. Metadata
// from other sources falls back to the ordinary filename rewrite.
func packumentTarballPath(pkg, version string, manifest map[string]json.RawMessage) string {
	if dist, ok := parseDistMap(manifest); ok {
		var reference string
		if json.Unmarshal(dist["tarball"], &reference) == nil {
			if u, err := url.Parse(reference); err == nil {
				prefix := "/" + pkg + "/-/"
				if _, tail, ok := strings.Cut(u.Path, prefix); ok {
					candidate := pkg + "/-/" + tail
					if path.Clean(candidate) == candidate && !strings.Contains(candidate, "\\") && isTarballSegs(strings.Split(candidate, "/")) {
						return candidate
					}
				}
			}
		}
	}
	_, name := splitScopeAndName(pkg)
	return pkg + "/-/" + resolveTarballFilename(name, version, manifest)
}

func rewritePackumentTarballs(raw []byte, baseURL, repoName, pkg string, canonical bool) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return raw, nil
	}
	rawVers, ok := doc["versions"]
	if !ok || len(rawVers) == 0 {
		return raw, nil
	}
	var versions map[string]map[string]json.RawMessage
	if err := json.Unmarshal(rawVers, &versions); err != nil {
		return nil, domain.Internal("invalid stored npm packument versions", err)
	}
	_, pkgName := splitScopeAndName(pkg)
	for ver, vObj := range versions {
		if vObj == nil {
			return nil, domain.Internal("invalid stored npm version manifest", nil)
		}
		tarballURL := buildTarballURL(baseURL, repoName, pkg, defaultTarballFilename(pkgName, ver))
		if !canonical {
			tarballURL = spi.AssetDownloadURL(baseURL, domain.Repository{Name: repoName}, domain.Asset{Path: packumentTarballPath(pkg, ver, vObj)})
		}
		distMap, _ := parseDistMap(vObj)
		if distMap == nil {
			distMap = make(map[string]json.RawMessage)
		}
		distMap["tarball"] = mustMarshalRaw(tarballURL)
		vObj["dist"] = mustMarshalRaw(distMap)
		versions[ver] = vObj
	}
	doc["versions"] = mustMarshalRaw(versions)
	return json.Marshal(doc)
}

func mergePackuments(base, overlay map[string]json.RawMessage, overwrite bool) map[string]json.RawMessage {
	res := make(map[string]json.RawMessage, len(base)+len(overlay))
	for k, v := range base {
		res[k] = v
	}
	for k, v := range overlay {
		if k == "versions" || k == "dist-tags" || k == "time" || k == "_attachments" {
			continue
		}
		if overwrite {
			res[k] = v
		} else if _, exists := res[k]; !exists {
			res[k] = v
		}
	}

	// Merge versions
	baseVers, _ := readPackumentMap[json.RawMessage](base["versions"])
	overVers, _ := readPackumentMap[json.RawMessage](overlay["versions"])
	for ver, val := range overVers {
		if overwrite {
			baseVers[ver] = val
		} else if _, exists := baseVers[ver]; !exists {
			baseVers[ver] = val
		}
	}
	res["versions"] = mustMarshalRaw(baseVers)

	// Merge dist-tags
	baseTags, _ := readPackumentMap[string](base["dist-tags"])
	overTags, _ := readPackumentMap[string](overlay["dist-tags"])
	for tag, ver := range overTags {
		if overwrite {
			baseTags[tag] = ver
		} else if _, exists := baseTags[tag]; !exists {
			baseTags[tag] = ver
		}
	}
	if len(baseTags) > 0 {
		res["dist-tags"] = mustMarshalRaw(baseTags)
	}

	// Merge time
	baseTime, _ := readPackumentMap[string](base["time"])
	overTime, _ := readPackumentMap[string](overlay["time"])
	for k, v := range overTime {
		if overwrite {
			baseTime[k] = v
		} else if _, exists := baseTime[k]; !exists {
			baseTime[k] = v
		}
	}
	if len(baseTime) > 0 {
		res["time"] = mustMarshalRaw(baseTime)
	}

	return res
}
