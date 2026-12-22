package npm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.ReindexableFormat = (*Driver)(nil)

func (d *Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	if repo.Type != domain.RepoTypeHosted {
		return spi.ReindexResult{}, domain.InvalidState("npm metadata reindex requires a hosted repository")
	}
	packages := make(map[string]struct{})
	err := spi.WalkRepositoryAssets(ctx, rt, repo.ID, "", func(asset domain.Asset) error {
		if pkg, ok := reindexTarballPackage(asset.Path); ok {
			packages[pkg] = struct{}{}
		}
		return nil
	})
	var result spi.ReindexResult
	if err != nil {
		return result, err
	}
	for _, pkg := range slices.Sorted(maps.Keys(packages)) {
		updated, err := d.reindexPackument(ctx, rt, repo, pkg, &result)
		if err != nil {
			return result, err
		}
		if updated {
			result.MetadataUpdated++
		}
	}
	return result, nil
}

func reindexTarballPackage(assetPath string) (string, bool) {
	pkg, tail, found := strings.Cut(assetPath, "/-/")
	if !found || !componentPackageName.MatchString(pkg) || !strings.HasSuffix(tail, ".tgz") {
		return "", false
	}
	return pkg, isTarballSegs(strings.Split(assetPath, "/"))
}

func (d *Driver) reindexPackument(ctx context.Context, rt spi.Runtime, repo domain.Repository, pkg string, result *spi.ReindexResult) (bool, error) {
	key := pkg + "/packument.json"
	updated := false
	err := spi.WithRepositoryAssetLock(ctx, rt, repo, key, func(ctx context.Context) error {
		doc, err := d.loadStoredPackument(ctx, repo, pkg, rt)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
		newPackage := doc == nil
		if newPackage {
			doc = map[string]json.RawMessage{"_id": mustMarshalRaw(pkg), "name": mustMarshalRaw(pkg)}
		}
		versions, err := readPackumentMap[map[string]json.RawMessage](doc["versions"])
		if err != nil {
			return domain.Internal("invalid stored npm version manifest", err)
		}
		published := make(map[string]bool, len(versions))
		for version, manifest := range versions {
			published[packumentTarballPath(pkg, version, manifest)] = true
		}
		times, _ := readPackumentMap[string](doc["time"])
		added := 0
		err = spi.WalkRepositoryAssets(ctx, rt, repo.ID, pkg+"/-/", func(asset domain.Asset) error {
			if name, ok := reindexTarballPackage(asset.Path); !ok || name != pkg {
				return nil
			}
			if published[asset.Path] {
				return nil
			}
			version, manifest, err := reindexVersion(ctx, rt, repo, pkg, asset)
			if err != nil {
				return err
			}
			if versions[version] != nil {
				return nil
			}
			versions[version] = manifest
			published[asset.Path] = true
			added++
			if _, ok := times[version]; !ok {
				times[version] = asset.CreatedAt.UTC().Format(time.RFC3339Nano)
			}
			return nil
		})
		if err != nil {
			return err
		}
		result.ArtifactsIndexed += int64(len(versions))
		if added == 0 {
			return nil
		}
		if newPackage {
			var latest string
			for _, version := range slices.Sorted(maps.Keys(versions)) {
				if latest == "" || spi.ComparePackageSemver(version, latest) > 0 {
					latest = version
				}
			}
			doc["dist-tags"] = mustMarshalRaw(map[string]string{"latest": latest})
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, ok := times["created"]; !ok {
			times["created"] = now
		}
		times["modified"] = now
		doc["time"] = mustMarshalRaw(times)
		doc["versions"] = mustMarshalRaw(versions)
		packument, err := encodeStoredPackument(doc)
		if err != nil {
			return err
		}
		writer, ok := rt.(spi.ReindexMetadataWriter)
		if !ok {
			return domain.InvalidState("npm reindex requires generated metadata storage")
		}
		_, err = writer.PutReindexMetadata(ctx, spi.PutAssetRequest{
			Repository: repo, RelPath: key, ContentType: "application/json", Body: bytes.NewReader(packument),
		})
		updated = err == nil
		return err
	})
	return updated, err
}

// Preserve the literal labels of migrated archives. Modern publishes still
// require strict SemVer, and reindexing cannot introduce arbitrary labels.
func reindexableVersion(v, origin string) bool {
	if spi.ValidPackageSemver(v) {
		return true
	}
	if origin != "migration" {
		return false
	}
	base, build, has := strings.Cut(v, "+")
	core, pre, hasPre := strings.Cut(base, "-")
	normalize := func(value string) string {
		parts := strings.Split(value, ".")
		for i, part := range parts {
			if len(part) > 1 && strings.Trim(part, "0123456789") == "" {
				parts[i] = strings.TrimLeft(part, "0")
				if parts[i] == "" {
					parts[i] = "0"
				}
			}
		}
		return strings.Join(parts, ".")
	}
	canonical := normalize(core)
	if hasPre {
		canonical += "-" + normalize(pre)
	}
	if has {
		canonical += "+" + build
	}
	return spi.ValidPackageSemver(canonical)
}

func reindexVersion(ctx context.Context, rt spi.Runtime, repo domain.Repository, pkg string, asset domain.Asset) (string, map[string]json.RawMessage, error) {
	current, body, err := rt.GetAsset(ctx, repo, asset.Path)
	if err != nil {
		return "", nil, err
	}
	defer body.Close()
	if current.SHA256 != asset.SHA256 {
		return "", nil, domain.Conflict("npm tarball changed during reindex")
	}
	raw, err := spi.GzipPackageFile(body, func(name string) bool { return name == "package/package.json" })
	if err != nil {
		return "", nil, err
	}
	var manifest map[string]json.RawMessage
	var name, version string
	if json.Unmarshal(raw, &manifest) != nil ||
		json.Unmarshal(manifest["name"], &name) != nil ||
		json.Unmarshal(manifest["version"], &version) != nil ||
		name != pkg || len(version) > 128 || !reindexableVersion(version, asset.Origin) {
		return "", nil, domain.InvalidInput("npm tarball has an invalid package name or version")
	}
	dist := map[string]string{"tarball": spi.AssetDownloadURL("", repo, asset)}
	if asset.SHA1 != "" {
		dist["shasum"] = asset.SHA1
	}
	if sha512, err := hex.DecodeString(asset.SHA512); err == nil && len(sha512) == 64 {
		dist["integrity"] = "sha512-" + base64.StdEncoding.EncodeToString(sha512)
	}
	manifest["dist"] = mustMarshalRaw(dist)
	return version, manifest, nil
}
