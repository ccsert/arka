package nuget

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const publishPath = "api/v2/package"

type Driver struct{}

var (
	_ spi.FormatDriver      = (*Driver)(nil)
	_ spi.ReindexableFormat = (*Driver)(nil)
)

func (*Driver) AllowsOverwrite(key string) bool {
	parts := strings.Split(key, "/")
	return len(parts) == 3 && (parts[0] == "v3-flatcontainer" || parts[0] == "v3-registration") && parts[2] == "index.json"
}

func New() *Driver { return &Driver{} }

func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "nuget", DisplayName: "NuGet v3",
		Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func (*Driver) ValidateConfig(json.RawMessage) error { return nil }

func (*Driver) ParsePath(p string) (string, *spi.Coordinate, error) {
	if strings.ContainsAny(p, "\\%?#\x00\r\n\t ") {
		return "", nil, domain.InvalidInput("invalid NuGet path")
	}
	if p == publishPath+"/" {
		return publishPath, nil, nil
	}
	parts := strings.Split(p, "/")
	for _, segment := range parts {
		if segment == "" || segment == "." || segment == ".." {
			return "", nil, domain.InvalidInput("invalid NuGet path segment")
		}
	}
	if len(parts) == 3 && (parts[0] == "v3-flatcontainer" || parts[0] == "v3-registration") && parts[2] == "index.json" {
		if !packageID.MatchString(parts[1]) {
			return "", nil, domain.InvalidInput("invalid NuGet package ID")
		}
		return strings.ToLower(p), nil, nil
	}
	if (len(parts) == 3 || len(parts) == 4 && parts[3] == "catalog.json") &&
		parts[0] == "v3-registration" && strings.HasSuffix(parts[2], ".json") {
		id, version := strings.ToLower(parts[1]), normalizeVersion(strings.TrimSuffix(parts[2], ".json"))
		if !packageID.MatchString(id) || version == "" {
			return "", nil, domain.InvalidInput("invalid NuGet registration path")
		}
		parts[1], parts[2] = id, version+".json"
		return strings.Join(parts, "/"), nil, nil
	}
	if len(parts) == 4 && parts[0] == "v3-flatcontainer" {
		id, ver, file := strings.ToLower(parts[1]), normalizeVersion(parts[2]), strings.ToLower(parts[3])
		if !packageID.MatchString(id) || ver == "" {
			return "", nil, domain.InvalidInput("invalid NuGet package ID or version")
		}
		coord := &spi.Coordinate{Name: id, Version: ver}
		switch {
		case file == id+".nuspec":
			return flatNuspecPath(id, ver), coord, nil
		case strings.HasPrefix(file, id+".") && strings.HasSuffix(file, ".nupkg") &&
			normalizeVersion(strings.TrimSuffix(strings.TrimPrefix(file, id+"."), ".nupkg")) == ver:
			return flatPackagePath(id, ver), coord, nil
		}
		return "", nil, domain.InvalidInput("invalid NuGet flat container filename")
	}
	lower := strings.ToLower(path.Base(p))
	ext := path.Ext(lower)
	if ext == ".nupkg" || ext == ".nuspec" {
		if len(parts) >= 3 {
			id, version := strings.ToLower(parts[len(parts)-3]), normalizeVersion(parts[len(parts)-2])
			if packageID.MatchString(id) && version != "" {
				coord := &spi.Coordinate{Name: id, Version: version}
				if ext == ".nuspec" && lower == id+ext {
					return flatNuspecPath(id, version), coord, nil
				}
				if ext == ".nupkg" && strings.HasPrefix(lower, id+".") &&
					normalizeVersion(strings.TrimSuffix(strings.TrimPrefix(lower, id+"."), ext)) == version {
					return flatPackagePath(id, version), coord, nil
				}
			}
		}
		if match := legacyName.FindStringSubmatch(strings.TrimSuffix(lower, ext)); match != nil {
			if ver := normalizeVersion(match[2]); packageID.MatchString(match[1]) && ver != "" {
				coord := &spi.Coordinate{Name: match[1], Version: ver}
				if ext == ".nupkg" {
					return flatPackagePath(coord.Name, ver), coord, nil
				}
				return flatNuspecPath(coord.Name, ver), coord, nil
			}
		}
	}
	return p, nil, nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, p, ct string, body io.Reader, sha string) (domain.Asset, error) {
	_, _, err := d.ParsePath(p)
	if err != nil {
		return domain.Asset{}, err
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".nupkg":
		return storePackageWithSpec(ctx, rt, repo, body, sha, true)
	case ".nuspec":
		raw, err := io.ReadAll(io.LimitReader(body, maxNuspecBytes+1))
		if err != nil || len(raw) > maxNuspecBytes {
			return domain.Asset{}, domain.InvalidInput("invalid or oversized NuGet nuspec")
		}
		m, err := readNuspec(bytes.NewReader(raw))
		if err != nil {
			return domain.Asset{}, err
		}
		return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: flatNuspecPath(strings.ToLower(m.ID), m.Version),
			Coordinate: packageCoordinate(m), Body: bytes.NewReader(raw), ContentType: "application/xml", ExpectedSHA256: sha})
	default:
		return domain.Asset{}, domain.InvalidInput("NuGet import requires .nupkg or .nuspec")
	}
}

func packageCoordinate(m metadata) *spi.Coordinate {
	attrs, _ := json.Marshal(m)
	return &spi.Coordinate{Name: strings.ToLower(m.ID), Version: m.Version, Attributes: attrs}
}

func storePackage(ctx context.Context, rt spi.Runtime, repo domain.Repository, body io.Reader, expected string) (domain.Asset, error) {
	return storePackageWithSpec(ctx, rt, repo, body, expected, false)
}

func storePackageWithSpec(ctx context.Context, rt spi.Runtime, repo domain.Repository, body io.Reader, expected string, preserveSpec bool) (domain.Asset, error) {
	f, size, err := spoolPackage(body)
	if err != nil {
		return domain.Asset{}, err
	}
	defer closeSpool(f)
	m, spec, err := packageNuspec(f, size)
	if err != nil {
		return domain.Asset{}, err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, io.NewSectionReader(f, 0, size)); err != nil {
		return domain.Asset{}, err
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	if expected != "" && !strings.EqualFold(expected, digest) {
		return domain.Asset{}, domain.ChecksumMismatch("NuGet package SHA-256 mismatch")
	}
	coord := packageCoordinate(m)
	pkg, specPath := flatPackagePath(coord.Name, coord.Version), flatNuspecPath(coord.Name, coord.Version)
	var asset domain.Asset
	err = spi.WithRepositoryAssetLock(ctx, rt, repo, pkg, func(ctx context.Context) error {
		existing, err := rt.HeadAsset(ctx, repo, pkg)
		if err == nil && !strings.EqualFold(existing.SHA256, digest) {
			return domain.Conflict("NuGet package version already exists")
		}
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
		writeSpec := true
		if preserveSpec {
			_, err := rt.HeadAsset(ctx, repo, specPath)
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
			writeSpec = err != nil
		}
		if writeSpec {
			if _, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: specPath,
				ContentType: "application/xml", Coordinate: coord, Body: bytes.NewReader(spec)}); err != nil {
				return err
			}
		}
		if existing.Path != "" {
			asset = existing
			return nil
		}
		asset, err = rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: pkg, ContentType: "application/octet-stream",
			Coordinate: coord, Body: io.NewSectionReader(f, 0, size), ExpectedSHA256: digest})
		return err
	})
	if err != nil {
		return domain.Asset{}, err
	}
	return asset, nil
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	p := req.RelPath
	if p == publishPath+"/" && strings.HasSuffix(strings.ToLower(r.URL.RawPath), "%2f") {
		writeError(w, domain.InvalidInput("invalid NuGet path segment"))
		return
	}
	var coord *spi.Coordinate
	if p != "" {
		var err error
		p, coord, err = d.ParsePath(p)
		if err != nil {
			writeError(w, err)
			return
		}
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodPut, http.MethodPost, http.MethodDelete:
		segments := strings.Split(p, "/")
		isDelete := r.Method == http.MethodDelete && len(segments) == 5 && strings.HasPrefix(p, publishPath+"/")
		isUpload := (r.Method == http.MethodPut || r.Method == http.MethodPost) && p == publishPath ||
			r.Method == http.MethodPut && p == ""
		if req.Repository.Type != domain.RepoTypeHosted || (!isDelete && !isUpload) {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		if isDelete {
			if err := deletePackage(ctx, rt, req.Repository, strings.ToLower(segments[3]), normalizeVersion(segments[4])); err != nil {
				writeError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		body, err := uploadBody(w, r)
		if err == nil {
			_, err = storePackage(ctx, rt, req.Repository, body, "")
		}
		if err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		switch {
		case p == "index.json" || p == "v3/index.json":
			writeError(w, serveJSON(w, r, localServiceIndex(req)))
		case p == "v3/search":
			writeError(w, serveSearch(w, r, req, rt))
		case strings.HasPrefix(p, "v3-flatcontainer/") && coord != nil:
			writeError(w, servePackage(w, r, req, rt, p, coord))
		case isRegistrationPath(p) || strings.HasPrefix(p, "v3-flatcontainer/") &&
			strings.HasSuffix(p, "/index.json") && strings.Count(p, "/") == 2:
			writeError(w, servePackageIndex(w, r, req, rt, p))
		default:
			writeError(w, domain.NotFound("NuGet resource not found"))
		}
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func isRegistrationPath(p string) bool {
	if !strings.HasPrefix(p, "v3-registration/") || !strings.HasSuffix(p, ".json") {
		return false
	}
	parts := strings.Split(p, "/")
	return len(parts) == 3 || len(parts) == 4 && parts[3] == "catalog.json"
}

func deletePackage(ctx context.Context, rt spi.Runtime, repo domain.Repository, id, ver string) error {
	if !packageID.MatchString(id) || ver == "" {
		return domain.InvalidInput("invalid NuGet package ID or version")
	}
	pkg := flatPackagePath(id, ver)
	return spi.WithRepositoryAssetLock(ctx, rt, repo, pkg, func(ctx context.Context) error {
		found := false
		for _, p := range []string{pkg, flatNuspecPath(id, ver)} {
			err := rt.DeleteAsset(ctx, repo, p)
			if err == nil {
				found = true
			} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
		}
		if !found {
			return domain.NotFound("NuGet package not found")
		}
		return nil
	})
}

func repositories(ctx context.Context, req spi.ProtocolRequest, rt spi.Runtime) ([]domain.Repository, error) {
	if req.Repository.Type == domain.RepoTypeGroup {
		return rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
	}
	return []domain.Repository{req.Repository}, nil
}

func servePackage(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, p string, coord *spi.Coordinate) error {
	members, err := repositories(r.Context(), req, rt)
	if err != nil {
		return err
	}
	archive := strings.HasSuffix(p, ".nupkg")
	for _, repo := range members {
		switch repo.Type {
		case domain.RepoTypeProxy:
			upstream, opts := upstreamResource(r.Context(), rt, repo, "PackageBaseAddress", p, false)
			opts.Coordinate = coord
			_, found, err := spi.ResolveProxyAsset(r.Context(), rt, upstream, p, opts)
			if err != nil {
				return err
			}
			if !found {
				continue
			}
		case domain.RepoTypeHosted:
			if !archive {
				// The nupkg is the publication marker. A failed pair write must not expose an orphan nuspec.
				_, err := rt.HeadAsset(r.Context(), repo, flatPackagePath(coord.Name, coord.Version))
				if domain.IsCode(err, domain.ErrCodeNotFound) {
					continue
				}
				if err != nil {
					return err
				}
			}
		default:
			continue
		}
		opts := spi.ServeAssetOptions{AllowPresignRedirect: archive}
		if !archive {
			opts.ContentTypeOverride = "application/xml"
		}
		err := spi.ServeAsset(w, r, rt, repo, p, opts)
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
	}
	return domain.NotFound("NuGet package file not found")
}

func serveJSON(w http.ResponseWriter, r *http.Request, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(raw)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(raw))
	return nil
}

func writeError(w http.ResponseWriter, err error) {
	if spi.WritePolicyProblem(w, err) {
		return
	}
	if err == nil {
		return
	}
	if e, ok := domain.AsError(err); ok {
		if e.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		}
		http.Error(w, e.Message, e.Status)
	} else {
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}
}

func endpoint(base, name string) string {
	return strings.TrimRight(base, "/") + "/repository/" + name + "/"
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	index := endpoint(base, repo.Name) + "v3/index.json"
	out := []spi.ClientSnippet{
		{Title: "Add a NuGet source", Language: "bash", Content: "dotnet nuget add source '" + index + "' --name arka"},
		{Title: "nuget.config", Language: "xml", Content: `<configuration><packageSources><add key="arka" value="` + html.EscapeString(index) + `" protocolVersion="3" /></packageSources></configuration>`},
	}
	if repo.Type == domain.RepoTypeHosted || repo.Type == "" {
		out = append(out, spi.ClientSnippet{Title: "Push a NuGet package", Language: "bash", Content: "dotnet nuget push PACKAGE.nupkg --source arka --api-key ARKA_TOKEN"})
	}
	return out
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Metadata, ".nupkg", ".snupkg"), Compare: func(a, b string) int { return compareVersions(normalizeVersion(a), normalizeVersion(b)) }}
}
