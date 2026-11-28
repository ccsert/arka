package swift

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path"
	"sort"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type releaseLink struct {
	URL string `json:"url"`
}
type releases struct {
	Releases map[string]releaseLink `json:"releases"`
}
type resource struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Checksum string `json:"checksum"`
}
type release struct {
	ID        string          `json:"id"`
	Version   string          `json:"version"`
	Resources []resource      `json:"resources"`
	Metadata  json.RawMessage `json:"metadata"`
}

func storeRelease(ctx context.Context, rt spi.Runtime, repo domain.Repository, c *spi.Coordinate, body io.Reader, meta json.RawMessage, sha string) (domain.Asset, error) {
	file, size, cleanup, err := spi.SpoolPackage(body, spi.PackageArchiveLimit)
	if err != nil {
		return domain.Asset{}, err
	}
	defer cleanup()
	return storeReleaseFile(ctx, rt, repo, c, file, size, meta, sha)
}

func storeReleaseFile(ctx context.Context, rt spi.Runtime, repo domain.Repository, c *spi.Coordinate, file *os.File, size int64, meta json.RawMessage, sha string) (domain.Asset, error) {
	noMetadata := len(meta) == 0
	if noMetadata {
		meta = json.RawMessage("{}")
	}
	var fields map[string]json.RawMessage
	if len(meta) > spi.PackageMetadataLimit || json.Unmarshal(meta, &fields) != nil || fields == nil {
		return domain.Asset{}, domain.InvalidInput("Swift release metadata must be a JSON object")
	}
	manifest, err := spi.ZipPackageFile(file, size, func(entry string) bool {
		dir := path.Dir(entry)
		return path.Base(entry) == "Package.swift" && (dir == "." || spi.ValidPackagePart(dir))
	})
	if err != nil {
		return domain.Asset{}, err
	}
	companions := []spi.PackageCompanion{{Path: releaseDir(c) + "metadata.json", ContentType: jsonType, Data: meta, PreserveExisting: noMetadata}}
	if manifest != nil {
		companions = append(companions, spi.PackageCompanion{Path: releaseDir(c) + "Package.swift", ContentType: manifestType, Data: manifest})
	}
	return spi.StorePackageArchive(ctx, rt, repo, archivePath(c), archiveType, sha, file, c, companions...)
}

func serveReleases(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, c *spi.Coordinate, root string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	out := releases{Releases: map[string]releaseLink{}}
	seen := map[string]bool{}
	for _, member := range members {
		add := func(v string) error {
			cursor := *c
			cursor.Version = v
			if seen[v] || !spi.ValidPackageSemver(v) {
				return nil
			}
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, archivePath(&cursor))
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				seen[v] = true
				return nil
			}
			if visible {
				seen[v] = true
				out.Releases[v] = releaseLink{URL: root + "/" + releasePath(&cursor)}
			}
			return err
		}
		if member.Type == domain.RepoTypeProxy {
			data, err := spi.ReadPackageMetadata(ctx, rt, member, packagePath(c))
			if spi.PackageMemberMiss(err, req) || domain.IsCode(err, domain.ErrCodeQuarantined) {
				continue
			}
			if err != nil {
				return err
			}
			var upstream releases
			if json.Unmarshal(data, &upstream) != nil || upstream.Releases == nil {
				return domain.UpstreamError("invalid Swift release index", nil)
			}
			for v := range upstream.Releases {
				if err := add(v); err != nil {
					return err
				}
			}
			continue
		}
		if err := spi.WalkRepositoryAssets(ctx, rt, member.ID, "packages/"+packagePath(c)+"/", func(a domain.Asset) error {
			clean, coord, err := New().ParsePath(a.Path)
			if err != nil || clean != archivePath(coord) || packagePath(coord) != packagePath(c) {
				return nil
			}
			return add(coord.Version)
		}); err != nil {
			return err
		}
	}
	if len(out.Releases) == 0 {
		return domain.NotFound("Swift package not found")
	}
	return spi.ServePackageJSON(w, r, jsonType, out)
}

func serveRelease(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, c *spi.Coordinate, manifest bool) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	for _, member := range members {
		asset, err := spi.CheckDownloadAllowed(ctx, rt, member, archivePath(c))
		if member.Type == domain.RepoTypeProxy && domain.IsCode(err, domain.ErrCodeNotFound) && !manifest {
			returnErr := serveProxyRelease(w, r, rt, member, c)
			if spi.PackageMemberMiss(returnErr, req) {
				continue
			}
			return returnErr
		}
		if member.Type == domain.RepoTypeProxy && manifest && domain.IsCode(err, domain.ErrCodeNotFound) {
			asset, err = spi.ResolvePackageDownload(ctx, rt, member, archivePath(c), archiveOptions(c))
		}
		if spi.PackageMemberMiss(err, req) {
			continue
		}
		if err != nil {
			return err
		}
		if member.Type == domain.RepoTypeProxy && !manifest {
			return serveProxyRelease(w, r, rt, member, c)
		}
		if manifest {
			target := releaseDir(c) + "Package.swift"
			if member.Type == domain.RepoTypeProxy {
				target = releasePath(c) + "/Package.swift"
				_, err = spi.ResolvePackageDownload(ctx, rt, member, target, spi.ProxyCacheOptions{Mutable: true, Coordinate: c, ContentType: manifestType, MaxBytes: spi.PackageMetadataLimit})
				if err != nil {
					return err
				}
			}
			return spi.ServeAsset(w, r, rt, member, target, spi.ServeAssetOptions{ContentTypeOverride: manifestType})
		}
		metadata, err := spi.ReadStoredPackageMetadata(ctx, rt, member, releaseDir(c)+"metadata.json")
		if err != nil {
			return err
		}
		return spi.ServePackageJSON(w, r, jsonType, release{ID: c.Namespace + "." + c.Name, Version: c.Version,
			Resources: []resource{{Name: "source-archive", Type: archiveType, Checksum: asset.SHA256}}, Metadata: metadata})
	}
	return domain.NotFound("Swift release not found")
}

func serveProxyRelease(w http.ResponseWriter, r *http.Request, rt spi.Runtime, member domain.Repository, c *spi.Coordinate) error {
	data, err := spi.ReadPackageMetadata(r.Context(), rt, member, releasePath(c))
	if err != nil {
		return err
	}
	if !json.Valid(data) {
		return domain.UpstreamError("invalid Swift release metadata", nil)
	}
	spi.ServePackageData(w, r, jsonType, data)
	return nil
}

func serveIdentifiers(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) error {
	ctx := r.Context()
	query := r.URL.Query().Get("url")
	if query == "" {
		return domain.InvalidInput("Swift identifier lookup requires a URL")
	}
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	found := map[string]bool{}
	for _, member := range members {
		if member.Type != domain.RepoTypeHosted {
			continue
		}
		err := spi.WalkRepositoryAssets(ctx, rt, member.ID, "packages/", func(a domain.Asset) error {
			if path.Base(a.Path) != "metadata.json" {
				return nil
			}
			_, c, err := New().ParsePath(a.Path)
			if err != nil {
				return nil
			}
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, archivePath(c))
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				return nil
			}
			if err != nil || !visible {
				return err
			}
			raw, err := spi.ReadStoredPackageMetadata(ctx, rt, member, a.Path)
			if domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeQuarantined) {
				return nil
			}
			if err != nil {
				return err
			}
			var meta struct {
				RepositoryURL string `json:"repositoryURL"`
			}
			if json.Unmarshal(raw, &meta) == nil && meta.RepositoryURL == query {
				found[c.Namespace+"."+c.Name] = true
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	out := struct {
		Identifiers []string `json:"identifiers"`
	}{Identifiers: make([]string, 0, len(found))}
	for id := range found {
		out.Identifiers = append(out.Identifiers, id)
	}
	sort.Strings(out.Identifiers)
	return spi.ServePackageJSON(w, r, jsonType, out)
}
