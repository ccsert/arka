package ohpm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type packument struct {
	Name     string                                `json:"name"`
	Versions map[string]map[string]json.RawMessage `json:"versions"`
	Tags     map[string]string                     `json:"dist-tags"`
}

type attachment struct {
	Data   []byte `json:"data"`
	Length *int   `json:"length"`
}

var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.+-]+)?$`)

func inferVersion(pkg, file string) string {
	stem := strings.TrimSuffix(strings.TrimSuffix(file, ".har"), ".tgz")
	name := path.Base(pkg)
	for _, prefix := range []string{name + "-", strings.ReplaceAll(strings.TrimPrefix(pkg, "@"), "/", "-") + "-"} {
		version, ok := strings.CutPrefix(stem, prefix)
		if ok && versionPattern.MatchString(version) {
			return version
		}
	}
	return ""
}

func emptyPackument(pkg string) packument {
	return packument{Name: pkg, Versions: map[string]map[string]json.RawMessage{}, Tags: map[string]string{}}
}

func boundedJSON(body io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(body, spi.PackageMetadataLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > spi.PackageMetadataLimit {
		return nil, domain.InvalidInput("OHPM metadata exceeds the size limit")
	}
	return raw, nil
}

func decodePackument(raw []byte, pkg string) (packument, error) {
	result := emptyPackument(pkg)
	if err := json.Unmarshal(raw, &result); err != nil || (result.Name != "" && result.Name != pkg) {
		return result, domain.InvalidInput("invalid OHPM packument")
	}
	if result.Tags == nil {
		result.Tags = map[string]string{}
	}
	if result.Versions == nil {
		result.Versions = map[string]map[string]json.RawMessage{}
	}
	result.Name = pkg
	return result, nil
}

func tarballOf(meta map[string]json.RawMessage) (map[string]json.RawMessage, string, bool) {
	var dist map[string]json.RawMessage
	var tarball string
	if json.Unmarshal(meta["dist"], &dist) != nil || json.Unmarshal(dist["tarball"], &tarball) != nil {
		return nil, "", false
	}
	u, err := url.Parse(tarball)
	if err != nil {
		return nil, "", false
	}
	file := path.Base(u.Path)
	return dist, file, spi.ValidPackagePart(file) && isArchive(file)
}

func setJSON(fields map[string]json.RawMessage, key string, value any) {
	fields[key], _ = json.Marshal(value)
}

func storePackument(ctx context.Context, rt spi.Runtime, repo domain.Repository, p route, data []byte, sha string) (domain.Asset, error) {
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: p.metadata(), Body: bytes.NewReader(data),
		ContentType: "application/json", Coordinate: p.coordinate(), ExpectedSHA256: sha})
}

func putArchive(ctx context.Context, rt spi.Runtime, repo domain.Repository, p route, file, version string, data io.Reader, sha string) (domain.Asset, error) {
	coord := p.coordinate()
	coord.Version = version
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: p.archive(file), Body: data,
		ContentType: "application/octet-stream", Coordinate: coord, ExpectedSHA256: sha})
}

func loadPackument(ctx context.Context, rt spi.Runtime, repo domain.Repository, p route) (packument, error) {
	if repo.Type == domain.RepoTypeProxy {
		_, found, err := spi.ResolveProxyAsset(ctx, rt, repo, p.metadata(), spi.ProxyCacheOptions{
			Coordinate: p.coordinate(), Mutable: true, MaxBytes: spi.PackageMetadataLimit, UpstreamPaths: []string{p.pkg}})
		if err != nil {
			return packument{}, err
		}
		if !found {
			return packument{}, domain.NotFound("upstream OHPM package not found")
		}
	}
	raw, err := spi.ReadStoredPackageMetadata(ctx, rt, repo, p.metadata())
	if err != nil {
		return packument{}, err
	}
	return decodePackument(raw, p.pkg)
}

func servePackument(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, p route) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	result := emptyPackument(p.pkg)
	var inferredLatest string
	root := spi.RepositoryURL(req.BaseURL, req.Repository)
	for _, repo := range members {
		incoming, err := loadPackument(ctx, rt, repo, p)
		skippable := domain.IsCode(err, domain.ErrCodeNotFound) || (req.Repository.Type == domain.RepoTypeGroup && domain.IsCode(err, domain.ErrCodeForbidden))
		if err != nil && !skippable {
			return err
		}
		if skippable {
			incoming = emptyPackument(p.pkg)
		}
		inferred := make(map[string]bool)
		if repo.Type == domain.RepoTypeHosted {
			err = spi.WalkRepositoryAssets(ctx, rt, repo.ID, p.pkg+"/-/", func(asset domain.Asset) error {
				if path.Dir(asset.Path) != p.pkg+"/-" || !isArchive(asset.Path) {
					return nil
				}
				file := path.Base(asset.Path)
				version := inferVersion(p.pkg, file)
				if version == "" || incoming.Versions[version] != nil || result.Versions[version] != nil {
					return nil
				}
				verified, body, err := spi.ReadAssetGuarded(ctx, rt, repo, asset.Path)
				if spi.PackageMemberMiss(err, req) || domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeQuarantined) {
					return nil
				}
				if err != nil {
					return err
				}
				defer body.Close()
				meta := inferredVersionMetadata(body, p.pkg, version, verified)
				incoming.Versions[version] = meta
				if skippable {
					inferred[version] = true
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		visibleVersions := map[string]bool{}
		for version, meta := range incoming.Versions {
			dist, file, ok := tarballOf(meta)
			if !ok {
				continue
			}
			visible, err := spi.PackageIndexVisible(ctx, rt, repo, p.archive(file))
			if err != nil {
				return err
			}
			if !visible {
				continue
			}
			visibleVersions[version] = true
			if inferred[version] && (inferredLatest == "" || compareVersions(version, inferredLatest) > 0) {
				inferredLatest = version
			}
			if _, exists := result.Versions[version]; !exists {
				setJSON(dist, "tarball", root+"/"+p.archive(file))
				setJSON(meta, "dist", dist)
				result.Versions[version] = meta
			}
		}
		for tag, version := range incoming.Tags {
			if _, exists := result.Tags[tag]; !exists && visibleVersions[version] {
				result.Tags[tag] = version
			}
		}
	}
	if len(result.Versions) == 0 {
		return domain.NotFound("OHPM package not found")
	}
	if inferredLatest != "" && result.Tags["latest"] == "" {
		result.Tags["latest"] = inferredLatest
	}
	w.Header().Set("package-type", "ohpm")
	if p.kind == "tags" {
		if p.tag != "" {
			value, exists := result.Tags[p.tag]
			if !exists {
				return domain.NotFound("OHPM tag not found")
			}
			return spi.ServePackageJSON(w, r, "application/json", value)
		}
		return spi.ServePackageJSON(w, r, "application/json", result.Tags)
	}
	return spi.ServePackageJSON(w, r, "application/json", result)
}

func inferredVersionMetadata(body io.Reader, pkg, version string, asset domain.Asset) map[string]json.RawMessage {
	meta := readArchiveManifest(body, pkg, version)
	if meta == nil {
		meta = map[string]json.RawMessage{}
	}
	setJSON(meta, "name", pkg)
	setJSON(meta, "version", version)
	setJSON(meta, "dist", map[string]string{"tarball": asset.Path, "shasum": asset.SHA1})
	return meta
}

// Compare SemVer precedence, ignoring build metadata. Prefer a stable
// version for the default tag when any stable version is available.
func compareVersions(a, b string) int {
	coreA, _, _ := strings.Cut(a, "+")
	coreB, _, _ := strings.Cut(b, "+")
	releaseA, preA, _ := strings.Cut(coreA, "-")
	releaseB, preB, _ := strings.Cut(coreB, "-")
	if (preA == "") != (preB == "") {
		if preA == "" {
			return 1
		}
		return -1
	}
	if order := slices.CompareFunc(strings.Split(releaseA, "."), strings.Split(releaseB, "."), compareVersionParts); order != 0 {
		return order
	}
	if order := slices.CompareFunc(strings.Split(preA, "."), strings.Split(preB, "."), compareVersionParts); order != 0 {
		return order
	}
	return strings.Compare(a, b)
}

func compareVersionParts(a, b string) int {
	isNumeric := func(part string) bool {
		return part != "" && strings.Trim(part, "0123456789") == ""
	}
	numA, numB := isNumeric(a), isNumeric(b)
	if numA != numB {
		if numA {
			return -1
		}
		return 1
	}
	if numA {
		a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
		if len(a) != len(b) {
			return len(a) - len(b)
		}
	}
	return strings.Compare(a, b)
}

func archiveOptions(rt spi.Runtime, p route) spi.ProxyCacheOptions {
	return spi.ProxyCacheOptions{Coordinate: p.coordinate(), Fetch: func(ctx context.Context, repo domain.Repository, rel string) (*spi.UpstreamResponse, error) {
		metadata, err := loadPackument(ctx, rt, repo, p)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil, err
		}
		for _, version := range metadata.Versions {
			dist, name, ok := tarballOf(version)
			if ok && name == p.file {
				var rawURL string
				_ = json.Unmarshal(dist["tarball"], &rawURL)
				return spi.FetchPackageUpstream(ctx, rt, repo, rel, spi.UpstreamFetchOptions{Reference: spi.ResolveUpstreamReference(strings.TrimRight(repo.Upstream.URL, "/")+"/"+p.pkg, rawURL)})
			}
		}
		return rt.FetchUpstream(ctx, repo, rel)
	}}
}

func publish(r *http.Request, rt spi.Runtime, repo domain.Repository, p route) error {
	ctx := r.Context()
	raw, err := boundedJSON(r.Body)
	if err != nil {
		return err
	}
	incoming, err := decodePackument(raw, p.pkg)
	if err != nil {
		return err
	}
	var input struct {
		Attachments map[string]attachment `json:"_attachments"`
	}
	if json.Unmarshal(raw, &input) != nil || len(input.Attachments) == 0 || len(incoming.Versions) == 0 {
		return domain.InvalidInput("OHPM publish requires versions and attachments")
	}
	previous, err := loadPackument(ctx, rt, repo, p)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		previous = emptyPackument(p.pkg)
	} else if err != nil {
		return err
	}
	type upload struct {
		version string
		payload []byte
	}
	files := make(map[string]upload)
	for version, meta := range incoming.Versions {
		if !versionPattern.MatchString(version) {
			return domain.InvalidInput("invalid OHPM version")
		}
		dist, file, ok := tarballOf(meta)
		if !ok {
			return domain.InvalidInput("OHPM version is missing dist.tarball")
		}
		if _, exists := previous.Versions[version]; exists {
			return domain.Conflict("OHPM version already exists")
		}
		payload, exists := input.Attachments[file]
		if !exists && strings.HasPrefix(p.pkg, "@") {
			// The native client prepends the package scope to attachment filenames.
			scope, _, _ := strings.Cut(p.pkg, "/")
			payload, exists = input.Attachments[scope+"/"+file]
		}
		if !exists || len(payload.Data) == 0 || (payload.Length != nil && len(payload.Data) != *payload.Length) || files[file].version != "" {
			return domain.InvalidInput("invalid OHPM attachment")
		}
		files[file] = upload{version: version, payload: payload.Data}
		setJSON(dist, "tarball", p.archive(file))
		setJSON(meta, "dist", dist)
		setJSON(meta, "name", p.pkg)
		setJSON(meta, "version", version)
	}
	if len(files) != len(input.Attachments) {
		return domain.InvalidInput("OHPM publish contains unreferenced attachments")
	}
	maps.Copy(previous.Versions, incoming.Versions)
	for tag, version := range incoming.Tags {
		if !spi.ValidPackagePart(tag) || previous.Versions[version] == nil {
			return domain.InvalidInput("OHPM tag references an unknown version")
		}
		previous.Tags[tag] = version
	}
	for file := range files {
		if _, err := rt.HeadAsset(ctx, repo, p.archive(file)); err == nil {
			return domain.Conflict("OHPM attachment already exists")
		} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
	}
	var stored []string
	rollback := func() {
		for _, file := range stored {
			_ = rt.DeleteAsset(context.WithoutCancel(ctx), repo, p.archive(file))
		}
	}
	for file, item := range files {
		if _, err := putArchive(ctx, rt, repo, p, file, item.version, bytes.NewReader(item.payload), ""); err != nil {
			rollback()
			return err
		}
		stored = append(stored, file)
	}
	if err := save(ctx, rt, repo, p, previous); err != nil {
		rollback()
		return err
	}
	return nil
}

func updateTags(r *http.Request, rt spi.Runtime, repo domain.Repository, p route) error {
	ctx := r.Context()
	doc, err := loadPackument(ctx, rt, repo, p)
	if err != nil {
		return err
	}
	if r.Method == http.MethodDelete {
		if p.tag == "" {
			return domain.InvalidInput("OHPM tag is required")
		}
		delete(doc.Tags, p.tag)
	} else {
		raw, err := boundedJSON(r.Body)
		if err != nil {
			return err
		}
		next := map[string]string{}
		if p.tag == "" {
			err = json.Unmarshal(raw, &next)
		} else {
			var value string
			err = json.Unmarshal(raw, &value)
			next[p.tag] = value
		}
		if err != nil || next == nil {
			return domain.InvalidInput("invalid OHPM tags")
		}
		for tag, version := range next {
			if !spi.ValidPackagePart(tag) || doc.Versions[version] == nil {
				return domain.InvalidInput("OHPM tag references an unknown version")
			}
			doc.Tags[tag] = version
		}
	}
	return save(ctx, rt, repo, p, doc)
}

func save(ctx context.Context, rt spi.Runtime, repo domain.Repository, p route, doc packument) error {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	_, err = storePackument(ctx, rt, repo, p, data, "")
	return err
}
