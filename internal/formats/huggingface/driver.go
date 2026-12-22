package huggingface

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

var modelPart = regexp.MustCompile(`^[a-zA-Z0-9_](?:[a-zA-Z0-9_.-]{0,94}[a-zA-Z0-9_])?$`)

func New() *Driver { return &Driver{} }

func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "huggingface", DisplayName: "HuggingFace Hub",
		Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func (*Driver) ValidateConfig(json.RawMessage) error { return nil }

type modelFile struct {
	id, revision, name string
}

func parseFile(parts []string) (modelFile, bool) {
	if len(parts) > 1 && parts[0] == "models" {
		if f, ok := parseRepositoryFile(parts[1:]); ok {
			return f, true
		}
	}
	return parseRepositoryFile(parts)
}

func parseRepositoryFile(parts []string) (modelFile, bool) {
	for _, i := range []int{2, 1} {
		if len(parts) < i+3 || parts[i] != "resolve" {
			continue
		}
		id := strings.Join(parts[:i], "/")
		if validModelID(id) && !strings.ContainsAny(parts[i+1], "%?#") {
			return modelFile{id, parts[i+1], strings.Join(parts[i+2:], "/")}, true
		}
	}
	return modelFile{}, false
}

func validModelID(id string) bool {
	parts := strings.Split(id, "/")
	if len(parts) > 2 || strings.HasSuffix(id, ".git") {
		return false
	}
	for _, part := range parts {
		if !modelPart.MatchString(part) || strings.Contains(part, "--") || strings.Contains(part, "..") {
			return false
		}
	}
	return true
}

func validatePath(relPath string) ([]string, error) {
	parts := strings.Split(relPath, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.Contains(part, "\\") || strings.ContainsFunc(part, unicode.IsControl) {
			return nil, domain.InvalidInput("invalid Hugging Face path")
		}
	}
	return parts, nil
}

func (f modelFile) storagePath() string {
	return "models/" + f.id + "/resolve/" + f.revision + "/" + f.name
}

func (f modelFile) coordinate() *spi.Coordinate {
	org, model, ok := strings.Cut(f.id, "/")
	if !ok {
		model, org = org, ""
	}
	return &spi.Coordinate{Namespace: org, Name: model, Version: f.revision}
}

func (*Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	parts, err := validatePath(relPath)
	if err != nil {
		return "", nil, err
	}
	if isModelAPI(relPath) || strings.HasPrefix(relPath, "lfs/objects/") {
		return relPath, nil, nil
	}
	if f, ok := parseFile(parts); ok {
		return f.storagePath(), f.coordinate(), nil
	}
	return relPath, nil, nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	clean, coord, err := d.ParsePath(relPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if strings.HasPrefix(clean, "lfs/objects/") {
		oid := strings.TrimPrefix(clean, "lfs/objects/")
		if !validOID(oid) || (expectedSHA256 != "" && !strings.EqualFold(expectedSHA256, oid)) {
			return domain.Asset{}, domain.InvalidInput("invalid LFS object checksum")
		}
		expectedSHA256 = oid
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: clean, ContentType: contentType,
		Body: body, Coordinate: coord, ExpectedSHA256: expectedSHA256})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	parts, err := validatePath(req.RelPath)
	if err != nil {
		writeError(w, err)
		return
	}
	if id := batchModel(req.RelPath); r.Method == http.MethodPost && id != "" {
		if err := serveBatch(w, r, rt, req, id); err != nil {
			writeError(w, err)
		}
		return
	}

	perm := domain.PermRead
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if req.RelPath == "api/whoami-v2" && !req.Principal.Authenticated {
			writeError(w, domain.Unauthorized("authentication required"))
			return
		}
	case http.MethodPut, http.MethodDelete:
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
	switch {
	case isModelAPI(req.RelPath):
		if perm == domain.PermRead {
			err = serveAPI(w, r, rt, req, parts)
		} else {
			err = domain.NotFound("Hugging Face route not found")
		}
	case strings.HasPrefix(req.RelPath, "lfs/objects/"):
		err = serveLFSObject(w, r, rt, req, parts)
	default:
		if f, ok := parseFile(parts); ok {
			err = serveFile(w, r, rt, req, f)
		} else {
			err = domain.NotFound("Hugging Face file not found")
		}
	}
	if err != nil {
		writeError(w, err)
	}
}

func isModelAPI(relPath string) bool {
	return relPath == "api/whoami-v2" || relPath == "api/models" || strings.HasPrefix(relPath, "api/models/")
}

func escapedPath(val string) string {
	parts := strings.Split(val, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func members(ctx context.Context, rt spi.Runtime, req spi.ProtocolRequest) ([]domain.Repository, error) {
	if req.Repository.Type == domain.RepoTypeGroup {
		return rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
	}
	return []domain.Repository{req.Repository}, nil
}

func isWeight(filename string) bool {
	switch strings.ToLower(path.Ext(filename)) {
	case ".safetensors", ".gguf", ".bin", ".onnx", ".pt", ".pth", ".model", ".parquet":
		return true
	}
	return false
}

// isImmutableRevision returns true only when rev is a full 40-hex git commit SHA.
// Mutable branches/tags (e.g. "main") must use metadata revalidation so config and weights stay consistent.
func isImmutableRevision(rev string) bool {
	if len(rev) != 40 {
		return false
	}
	_, err := hex.DecodeString(rev)
	return err == nil
}

func serveFile(w http.ResponseWriter, r *http.Request, rt spi.Runtime, req spi.ProtocolRequest, f modelFile) error {
	ctx := r.Context()
	stored := f.storagePath()
	switch r.Method {
	case http.MethodPut:
		contentType := r.Header.Get("Content-Type")
		if contentType == "" {
			contentType = mime.TypeByExtension(path.Ext(f.name))
		}
		asset, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: req.Repository, RelPath: stored, Body: r.Body,
			ContentType: contentType, Coordinate: f.coordinate()})
		if err != nil {
			return err
		}
		w.Header().Set("X-Checksum-Sha256", asset.SHA256)
		w.WriteHeader(http.StatusCreated)
		return nil
	case http.MethodDelete:
		if err := rt.DeleteAsset(ctx, req.Repository, stored); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	repos, err := members(ctx, rt, req)
	if err != nil {
		return err
	}
	opts := spi.ServeAssetOptions{AllowPresignRedirect: true, AssetHeaders: func(h http.Header, asset domain.Asset) {
		h.Set("X-Repo-Commit", f.revision)
		h.Set("X-Linked-Etag", strconv.Quote(asset.SHA256))
		h.Set("X-Linked-Size", strconv.FormatInt(asset.SizeBytes, 10))
	}}
	for _, repo := range repos {
		if repo.Type == domain.RepoTypeProxy {
			upstreamPath := escapedPath(f.id + "/resolve/" + f.revision + "/" + f.name)
			_, found, err := spi.ResolveProxyAsset(ctx, rt, repo, stored, spi.ProxyCacheOptions{
				Mutable: !isImmutableRevision(f.revision), Coordinate: f.coordinate(), UpstreamPaths: []string{upstreamPath},
			})
			if err != nil {
				return err
			}
			if !found {
				continue
			}
		}
		if err := spi.ServeAsset(w, r, rt, repo, stored, opts); !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
	}
	return domain.NotFound("Hugging Face file not found")
}

func repositoryURL(base string, repo domain.Repository) string {
	return strings.TrimRight(base, "/") + "/repository/" + url.PathEscape(repo.Name)
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := repositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: "Download a model", Language: "bash", Content: "export HF_ENDPOINT='" + root + "'\nhf download org/model"},
		{Title: "Download a snapshot", Language: "python", Content: "from huggingface_hub import snapshot_download\nsnapshot_download('org/model', endpoint=" + strconv.Quote(root) + ")"},
		{Title: "Publish model weights", Language: "bash", Content: "curl --user '<username>:<token>' --upload-file model.safetensors '" + root + "/org/model/resolve/main/model.safetensors'"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Compare: spi.Unversioned}
}
