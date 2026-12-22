package raw

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Driver implements spi.FormatDriver for arbitrary binary/static files with Nexus 3 /repository/{repo}/{path} compatibility.
type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

func New() *Driver { return &Driver{} }

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "raw",
		DisplayName: "Raw",
		Description: "General-purpose hierarchical file and release asset repository with Nexus 3 URL compatibility.",
		Capabilities: spi.FormatCapabilities{
			HostedHTMLReports: true,
			RetentionRecovery: true,
			Hosted:            true,
			Proxy:             true,
			Group:             true,
			NexusPathCompat:   true, HostedDirectoryDelete: true,
		},
	}
}

func (d *Driver) ValidateConfig(_ json.RawMessage) error { return nil }

func (d *Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	cleaned, err := CleanRelPath(relPath)
	if err != nil {
		return "", nil, err
	}
	dir, file := path.Split(cleaned)
	dir = strings.Trim(dir, "/")
	return cleaned, &spi.Coordinate{
		Namespace: dir,
		Name:      file,
		Version:   "latest",
	}, nil
}

func (*Driver) SearchPathPrefixEquivalent(grantPrefix, selectorPath string) bool {
	prefix := strings.TrimSuffix(grantPrefix, "*")
	if !strings.HasSuffix(prefix, "/") || !strings.HasPrefix(selectorPath, "/") {
		return false
	}
	// A slash-terminated prefix can only match within the directory part of
	// a derived coordinate. The literal selector must also fix a non-space
	// first path character so CleanRelPath cannot add a match by trimming
	// leading whitespace from the stored path.
	literal := strings.TrimPrefix(selectorPath, "/")
	first, _ := utf8.DecodeRuneInString(literal)
	return literal != "" && first != '/' && !unicode.IsSpace(first)
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath string, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	cleanPath, coord, err := d.ParsePath(relPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if contentType == "" {
		contentType = detectContentType(cleanPath)
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        cleanPath,
		ContentType:    contentType,
		Body:           body,
		Coordinate:     coord,
		ExpectedSHA256: expectedSHA256,
	})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	cleanPath, coord, err := d.ParsePath(req.RelPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeProtocolError(w, err)
			return
		}
		d.serveRead(w, r, req, cleanPath, coord, rt)

	case http.MethodPut:
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "uploads are only supported on hosted repositories", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeProtocolError(w, err)
			return
		}
		contentType := r.Header.Get("Content-Type")
		if contentType == "" {
			contentType = detectContentType(cleanPath)
		}
		asset, err := rt.PutAsset(r.Context(), spi.PutAssetRequest{
			Repository:     req.Repository,
			RelPath:        cleanPath,
			ContentType:    contentType,
			Body:           r.Body,
			Coordinate:     coord,
			ExpectedSHA256: strings.TrimSpace(r.Header.Get("X-Checksum-Sha256")),
			ExpectedSHA1:   strings.TrimSpace(r.Header.Get("X-Checksum-Sha1")),
			ExpectedMD5:    strings.TrimSpace(r.Header.Get("X-Checksum-Md5")),
		})
		if err != nil {
			writeProtocolError(w, err)
			return
		}
		setAssetHeaders(w, asset)
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusCreated)

	case http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "deletes are only supported on hosted repositories", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeProtocolError(w, err)
			return
		}
		if err := rt.DeleteAsset(r.Context(), req.Repository, cleanPath); err != nil {
			writeProtocolError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *Driver) serveRead(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) {
	ctx := r.Context()
	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		d.serveLocal(w, r, req.Repository, cleanPath, rt)
	case domain.RepoTypeProxy:
		d.serveProxy(w, r, req.Repository, cleanPath, coord, rt)
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeProtocolError(w, err)
			return
		}
		var firstError error
		for _, m := range members {
			if m.Type == domain.RepoTypeHosted {
				if _, err := rt.HeadAsset(ctx, m, cleanPath); err == nil {
					d.serveLocal(w, r, m, cleanPath, rt)
					return
				}
			} else if m.Type == domain.RepoTypeProxy {
				found, err := d.tryProxyServe(w, r, m, cleanPath, coord, rt)
				if found && err == nil {
					return
				}
				if firstError == nil && err != nil && !domain.IsCode(err, domain.ErrCodeForbidden) && !domain.IsCode(err, domain.ErrCodeNotFound) {
					firstError = err
				}
			}
		}
		if firstError != nil {
			writeProtocolError(w, firstError)
			return
		}
		http.Error(w, "asset not found", http.StatusNotFound)
	}
}

func (d *Driver) serveLocal(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, rt spi.Runtime) {
	if err := spi.ServeAsset(w, r, rt, repo, cleanPath, spi.ServeAssetOptions{AllowPresignRedirect: true}); err != nil {
		writeProtocolError(w, err)
	}
}

func (d *Driver) serveProxy(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) {
	found, err := d.tryProxyServe(w, r, repo, cleanPath, coord, rt)
	if err != nil {
		writeProtocolError(w, err)
	} else if !found {
		http.Error(w, "asset not found", http.StatusNotFound)
	}
}

func (d *Driver) tryProxyServe(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) (bool, error) {
	return spi.ServeProxyDownload(w, r, rt, repo, cleanPath, spi.ProxyCacheOptions{
		Coordinate:  coord,
		ContentType: detectContentType(cleanPath),
	}, spi.ServeAssetOptions{AllowPresignRedirect: true})
}

func (d *Driver) ClientSnippets(baseURL string, repo domain.Repository) []spi.ClientSnippet {
	endpoint := fmt.Sprintf("%s/repository/%s", strings.TrimRight(baseURL, "/"), repo.Name)
	snippets := []spi.ClientSnippet{
		{
			Title:       "Download with curl (Nexus-compatible URL)",
			Language:    "bash",
			Description: "Drop-in replacement for Nexus 3 raw repositories.",
			Content:     fmt.Sprintf("curl -fSL %s/path/to/file.tar.gz -o file.tar.gz", endpoint),
		},
	}
	if repo.Type == domain.RepoTypeHosted {
		snippets = append(snippets, spi.ClientSnippet{
			Title:       "Upload with curl (Basic Auth or API Token)",
			Language:    "bash",
			Description: "Uploads bytes and verifies SHA-256 checksum automatically.",
			Content:     fmt.Sprintf("curl -fS -u <user>:<token> --upload-file ./file.tar.gz %s/releases/v1.0.0/file.tar.gz", endpoint),
		})
	}
	return snippets
}

// CleanRelPath validates and normalizes a repository-relative path, rejecting traversal attempts.
func CleanRelPath(raw string) (string, error) {
	trimmed := strings.TrimLeft(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", domain.InvalidInput("asset path cannot be empty")
	}
	if strings.Contains(trimmed, "\\") {
		return "", domain.InvalidInput("backslashes are not allowed in asset path")
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", domain.InvalidInput("invalid path segment in asset path")
		}
	}
	return path.Clean(trimmed), nil
}

func detectContentType(p string) string {
	if ext := path.Ext(p); ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
	}
	return "application/octet-stream"
}

func writeProtocolError(w http.ResponseWriter, err error) {
	if spi.WritePolicyProblem(w, err) {
		return
	}
	if de, ok := domain.AsError(err); ok {
		if de.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		}
		http.Error(w, de.Message, de.Status)
		return
	}
	http.Error(w, "internal server error", http.StatusInternalServerError)
}

func setAssetHeaders(w http.ResponseWriter, asset domain.Asset) {
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(asset.SizeBytes, 10))
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, asset.SHA256))
	w.Header().Set("X-Checksum-Sha256", asset.SHA256)
	w.Header().Set("X-Checksum-Sha1", asset.SHA1)
	w.Header().Set("X-Checksum-Md5", asset.MD5)
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Compare: spi.Unversioned}
}

func (*Driver) GroupFile(p string) bool {
	clean, err := CleanRelPath(p)
	return err == nil && clean == p
}
