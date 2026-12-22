package composer

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.ReindexableFormat = (*Driver)(nil)

var packagePart = regexp.MustCompile(`^[a-z0-9]+(?:[_.-][a-z0-9]+)*$`)
var versionPart = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+@~-]*$`)

func (*Driver) AllowsOverwrite(key string) bool {
	return key == "packages.json" || strings.HasPrefix(key, "p2/") && strings.HasSuffix(key, ".json")
}

func New() *Driver { return &Driver{} }

func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "composer", DisplayName: "Composer (PHP)",
		Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func (*Driver) ValidateConfig(json.RawMessage) error { return nil }

func validPackage(vendor, name string) bool {
	return packagePart.MatchString(vendor) && packagePart.MatchString(name)
}

func validVersion(version string) bool {
	return versionPart.MatchString(version) && !strings.Contains(version, "..")
}

func (*Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	parts := strings.Split(relPath, "/")
	for _, part := range parts {
		if part == "" || part == "." || strings.Contains(part, "..") || strings.ContainsAny(part, "\\\x00\r\n") {
			return "", nil, domain.InvalidInput("invalid Composer path")
		}
	}
	if parts[0] == "dists" {
		if len(parts) != 4 || !strings.HasSuffix(parts[3], ".zip") || !validPackage(parts[1], parts[2]) ||
			!validVersion(strings.TrimSuffix(parts[3], ".zip")) {
			return "", nil, domain.InvalidInput("invalid Composer distribution path")
		}
		return relPath, &spi.Coordinate{Namespace: parts[1], Name: parts[2], Version: strings.TrimSuffix(parts[3], ".zip")}, nil
	}
	return relPath, nil, nil
}

func distPath(c *spi.Coordinate) string {
	return "dists/" + c.Namespace + "/" + c.Name + "/" + c.Version + ".zip"
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	clean, coord, err := d.ParsePath(relPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if coord != nil || strings.HasSuffix(clean, ".zip") {
		return storeArchive(ctx, rt, repo, body, coord, expectedSHA256)
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: clean,
		ContentType: contentType, Body: body, ExpectedSHA256: expectedSHA256})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	clean, coord, err := d.ParsePath(req.RelPath)
	if err != nil {
		writeError(w, err)
		return
	}
	perm := domain.PermRead
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodPut, http.MethodPost, http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "mutation requires a hosted repository", http.StatusMethodNotAllowed)
			return
		}
		perm = domain.PermWrite
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := rt.Authorize(r.Context(), req.Principal, req.Repository, perm); err != nil {
		writeError(w, err)
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if coord != nil {
			err = serveDist(w, r, rt, req, coord)
		} else {
			err = serveMetadata(w, r, rt, req, clean)
		}
	case http.MethodDelete:
		if coord == nil {
			err = domain.NotFound("distribution not found")
		} else if err = rt.DeleteAsset(r.Context(), req.Repository, clean); err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
	case http.MethodPut, http.MethodPost:
		if r.Method == http.MethodPut && strings.HasPrefix(clean, "packages/upload/") {
			parts := strings.Split(clean, "/")
			if len(parts) == 5 && validPackage(parts[2], parts[3]) && validVersion(parts[4]) {
				coord = &spi.Coordinate{Namespace: parts[2], Name: parts[3], Version: parts[4]}
			}
		}
		if (r.Method == http.MethodPut && coord != nil) || (r.Method == http.MethodPost && clean == "packages/upload") {
			err = upload(w, r, rt, req.Repository, coord)
		} else {
			err = domain.NotFound("upload route not found")
		}
	}
	if err != nil {
		writeError(w, err)
	}
}

func upload(w http.ResponseWriter, r *http.Request, rt spi.Runtime, repo domain.Repository, coord *spi.Coordinate) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxArchiveBytes+(1<<20))
	var body io.Reader = r.Body
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media == "multipart/form-data" {
		reader, err := r.MultipartReader()
		if err != nil {
			return domain.InvalidInput("invalid multipart upload")
		}
		for {
			part, err := reader.NextPart()
			if err != nil {
				return domain.InvalidInput("missing package or file part")
			}
			if part.FormName() == "package" || part.FormName() == "file" {
				body = part
				break
			}
		}
	}
	asset, err := storeArchive(r.Context(), rt, repo, body, coord, "")
	if err != nil {
		return err
	}
	w.Header().Set("X-Checksum-Sha256", asset.SHA256)
	w.WriteHeader(http.StatusCreated)
	return nil
}

func repositoryURL(base string, repo domain.Repository) string {
	return strings.TrimRight(base, "/") + "/repository/" + url.PathEscape(repo.Name)
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := repositoryURL(base, repo)
	config, _ := json.MarshalIndent(map[string][]map[string]string{"repositories": {{"type": "composer", "url": root}}}, "", "  ")
	u, _ := url.Parse(root)
	host := "<host>"
	if u != nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	return []spi.ClientSnippet{
		{Title: "Composer repository", Language: "json", Content: string(config)},
		{Title: "Composer credentials", Language: "bash", Content: "composer config http-basic." + host + " '<username>' '<token>'"},
		{Title: "Publish a distribution", Language: "bash", Content: "curl --user '<username>:<token>' --upload-file package.zip '" + root + "/dists/vendor/package/1.0.0.zip'"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Index, ".zip"), Compare: func(a, b string) int {
		rank := func(s string) int {
			switch s {
			case "dev":
				return -4
			case "a", "alpha":
				return -3
			case "b", "beta":
				return -2
			case "rc":
				return -1
			case "p", "patch", "pl":
				return 1
			}
			return -5
		}
		return spi.CompareSegments(strings.ToLower(strings.TrimPrefix(a, "v")), strings.ToLower(strings.TrimPrefix(b, "v")), rank)
	}}
}
