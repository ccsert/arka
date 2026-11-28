package npm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	members, err := spi.MetadataMembers(ctx, rt, req)
	if err != nil {
		return spi.MetadataFile{}, err
	}
	rev := spi.NewMetadataRevision(req.Repository, "packument")
	rev.Add(pkg, req.BaseURL)
	type source struct {
		repo    domain.Repository
		asset   domain.Asset
		allowed map[string]bool
		raw     []byte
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
		if !m.Full {
			// A packument is one stored asset but can advertise differently authorized tarballs.
			rev.Add("scoped-tarballs")
			src.allowed, src.raw, err = d.visibleTarballs(inputCtx, rt, m, pkg, asset, rev)
			if err != nil {
				return spi.MetadataFile{}, err
			}
		}
		if age := core.ReleaseWindow(rt, m.Repository); age.Minutes != 0 {
			if src.raw == nil {
				src.raw, err = spi.ReadMetadataInput(inputCtx, rt, m.Repository, asset, 64<<20)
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
	return d.cache.File(ctx, rev.Key(), func() ([]byte, error) {
		var merged map[string]json.RawMessage
		for _, src := range sources {
			raw := src.raw
			if raw == nil {
				var err error
				inputCtx := core.WithProxyResourcePath(ctx, src.asset.Path, pkg)
				raw, err = spi.ReadMetadataInput(inputCtx, rt, src.repo, src.asset, 0)
				if err != nil {
					return nil, err
				}
			}
			if src.repo.Type == domain.RepoTypeProxy {
				if req.Repository.Type != domain.RepoTypeGroup && src.allowed == nil {
					return rewritePackumentTarballs(raw, req.BaseURL, req.Repository.Name, pkg, true), nil
				}
				raw = rewritePackumentTarballs(raw, req.BaseURL, req.Repository.Name, pkg, true)
			}
			if req.Repository.Type != domain.RepoTypeGroup && src.allowed == nil {
				return rewritePackumentTarballs(raw, req.BaseURL, req.Repository.Name, pkg, false), nil
			}
			var doc map[string]json.RawMessage
			if json.Unmarshal(raw, &doc) == nil && doc != nil {
				if src.allowed != nil {
					doc = scopedPackument(pkg, doc, src.allowed)
					if doc == nil {
						continue
					}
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
		return rewritePackumentTarballs(raw, req.BaseURL, req.Repository.Name, pkg, false), nil
	})
}

type proxyTarballs struct {
	raw   []byte
	paths []string
}

func (d *Driver) visibleTarballs(ctx context.Context, rt spi.Runtime, m spi.MetadataMember, pkg string, asset domain.Asset, rev *spi.MetadataRevision) (map[string]bool, []byte, error) {
	allowed := make(map[string]bool)
	if m.Repository.Type != domain.RepoTypeProxy {
		archives, err := m.Inventory(ctx, rt, pkg+"/-/", nil)
		if err != nil {
			return nil, nil, err
		}
		for _, a := range archives {
			rev.Asset(a)
			allowed[a.Path] = true
		}
		return allowed, nil, nil
	}
	input := spi.NewMetadataRevision(m.Repository, pkg)
	input.Asset(asset)
	catalog, err := d.proxyPaths.Get(ctx, input.Key(), func() (proxyTarballs, int, error) {
		raw, err := spi.ReadMetadataInput(ctx, rt, m.Repository, asset, 0)
		if err != nil {
			return proxyTarballs{}, 0, err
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

func scopedPackument(pkg string, doc map[string]json.RawMessage, allowed map[string]bool) map[string]json.RawMessage {
	var versions map[string]map[string]json.RawMessage
	if json.Unmarshal(doc["versions"], &versions) != nil {
		return nil
	}
	_, name := splitScopeAndName(pkg)
	for version, manifest := range versions {
		if !allowed[pkg+"/-/"+resolveTarballFilename(name, version, manifest)] {
			delete(versions, version)
		}
	}
	if len(versions) == 0 {
		return nil
	}
	var tags map[string]string
	_ = json.Unmarshal(doc["dist-tags"], &tags)
	for tag, version := range tags {
		if _, ok := versions[version]; !ok {
			delete(tags, tag)
		}
	}
	return map[string]json.RawMessage{"_id": mustMarshalRaw(pkg), "name": mustMarshalRaw(pkg), "versions": mustMarshalRaw(versions), "dist-tags": mustMarshalRaw(tags)}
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

	case http.MethodPut:
		if req.Repository.Type != domain.RepoTypeHosted {
			writeJSONError(w, http.StatusMethodNotAllowed, "dist-tags update requires a hosted repository")
			return
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeDomainError(w, err)
			return
		}
		raw, err := d.loadLocalPackument(ctx, req.Repository, pkg, rt)
		if err != nil {
			writeJSONError(w, http.StatusNotFound, "Not found")
			return
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
			writeJSONError(w, http.StatusInternalServerError, "invalid stored packument")
			return
		}
		versions := make(map[string]json.RawMessage)
		if rawVers, ok := doc["versions"]; ok && len(rawVers) > 0 {
			_ = json.Unmarshal(rawVers, &versions)
		}
		distTags := make(map[string]string)
		if rawTags, ok := doc["dist-tags"]; ok && len(rawTags) > 0 {
			_ = json.Unmarshal(rawTags, &distTags)
		}

		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "failed to read dist-tag body")
			return
		}

		if tag != "" {
			ver, err := parseDistTagVersionBody(bodyBytes)
			if err != nil || ver == "" {
				writeJSONError(w, http.StatusBadRequest, "invalid version in dist-tag request")
				return
			}
			if _, exists := versions[ver]; !exists {
				writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("version %q does not exist for package %q", ver, pkg))
				return
			}
			distTags[tag] = ver
		} else {
			var incomingTags map[string]string
			if err := json.Unmarshal(bodyBytes, &incomingTags); err != nil || len(incomingTags) == 0 {
				writeJSONError(w, http.StatusBadRequest, "invalid dist-tags map payload")
				return
			}
			for tName, ver := range incomingTags {
				tName = strings.TrimSpace(tName)
				ver = strings.TrimSpace(ver)
				if tName == "" || ver == "" {
					writeJSONError(w, http.StatusBadRequest, "dist-tag name and version cannot be empty")
					return
				}
				if _, exists := versions[ver]; !exists {
					writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("version %q does not exist for package %q", ver, pkg))
					return
				}
			}
			for tName, ver := range incomingTags {
				distTags[strings.TrimSpace(tName)] = strings.TrimSpace(ver)
			}
		}

		if err := d.saveUpdatedDistTags(ctx, req.Repository, pkg, doc, distTags, rt); err != nil {
			writeDomainError(w, err)
			return
		}
		respBody, _ := json.Marshal(struct {
			OK       bool              `json:"ok"`
			DistTags map[string]string `json:"dist-tags"`
		}{OK: true, DistTags: distTags})
		writeJSONBytes(w, r, respBody)

	case http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted {
			writeJSONError(w, http.StatusMethodNotAllowed, "dist-tags delete requires a hosted repository")
			return
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeDomainError(w, err)
			return
		}
		if tag == "" {
			writeJSONError(w, http.StatusBadRequest, "dist-tag name is required for delete")
			return
		}
		raw, err := d.loadLocalPackument(ctx, req.Repository, pkg, rt)
		if err != nil {
			writeJSONError(w, http.StatusNotFound, "Not found")
			return
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
			writeJSONError(w, http.StatusInternalServerError, "invalid stored packument")
			return
		}
		versions := make(map[string]json.RawMessage)
		if rawVers, ok := doc["versions"]; ok && len(rawVers) > 0 {
			_ = json.Unmarshal(rawVers, &versions)
		}
		distTags := make(map[string]string)
		if rawTags, ok := doc["dist-tags"]; ok && len(rawTags) > 0 {
			_ = json.Unmarshal(rawTags, &distTags)
		}
		if tag == "latest" && (len(distTags) > 1 || len(versions) > 0) {
			writeJSONError(w, http.StatusBadRequest, "cannot delete latest dist-tag while package versions or other dist-tags exist")
			return
		}
		if _, exists := distTags[tag]; !exists {
			writeJSONError(w, http.StatusNotFound, "dist-tag not found")
			return
		}
		delete(distTags, tag)

		if err := d.saveUpdatedDistTags(ctx, req.Repository, pkg, doc, distTags, rt); err != nil {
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
	timeMap := make(map[string]string)
	if rawTime, ok := doc["time"]; ok && len(rawTime) > 0 {
		_ = json.Unmarshal(rawTime, &timeMap)
	}
	timeMap["modified"] = time.Now().UTC().Format(time.RFC3339Nano)
	doc["time"] = mustMarshalRaw(timeMap)

	updatedBytes, err := json.Marshal(doc)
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

func (d *Driver) loadLocalPackument(ctx context.Context, repo domain.Repository, pkg string, rt spi.Runtime) ([]byte, error) {
	_, rc, err := rt.GetAsset(ctx, repo, pkg+"/packument.json")
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func rewritePackumentTarballs(raw []byte, baseURL, repoName, pkg string, canonical bool) []byte {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return raw
	}
	rawVers, ok := doc["versions"]
	if !ok || len(rawVers) == 0 {
		return raw
	}
	var versions map[string]map[string]json.RawMessage
	if err := json.Unmarshal(rawVers, &versions); err != nil {
		return raw
	}
	_, pkgName := splitScopeAndName(pkg)
	for ver, vObj := range versions {
		filename := resolveTarballFilename(pkgName, ver, vObj)
		if canonical {
			filename = defaultTarballFilename(pkgName, ver)
		}
		distMap, _ := parseDistMap(vObj)
		if distMap == nil {
			distMap = make(map[string]json.RawMessage)
		}
		distMap["tarball"] = mustMarshalRaw(buildTarballURL(baseURL, repoName, pkg, filename))
		vObj["dist"] = mustMarshalRaw(distMap)
		versions[ver] = vObj
	}
	doc["versions"] = mustMarshalRaw(versions)
	out, err := json.Marshal(doc)
	if err != nil {
		return raw
	}
	return out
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
	baseVers := make(map[string]json.RawMessage)
	if raw, ok := base["versions"]; ok {
		_ = json.Unmarshal(raw, &baseVers)
	}
	overVers := make(map[string]json.RawMessage)
	if raw, ok := overlay["versions"]; ok {
		_ = json.Unmarshal(raw, &overVers)
	}
	for ver, val := range overVers {
		if overwrite {
			baseVers[ver] = val
		} else if _, exists := baseVers[ver]; !exists {
			baseVers[ver] = val
		}
	}
	res["versions"] = mustMarshalRaw(baseVers)

	// Merge dist-tags
	baseTags := make(map[string]string)
	if raw, ok := base["dist-tags"]; ok {
		_ = json.Unmarshal(raw, &baseTags)
	}
	overTags := make(map[string]string)
	if raw, ok := overlay["dist-tags"]; ok {
		_ = json.Unmarshal(raw, &overTags)
	}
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
	baseTime := make(map[string]string)
	if raw, ok := base["time"]; ok {
		_ = json.Unmarshal(raw, &baseTime)
	}
	overTime := make(map[string]string)
	if raw, ok := overlay["time"]; ok {
		_ = json.Unmarshal(raw, &overTime)
	}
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
