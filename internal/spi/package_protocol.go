package spi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

const PackageMetadataLimit = 16 << 20

var packagePathPart = regexp.MustCompile(`^[a-zA-Z0-9._+@~-]+$`)

func ValidPackagePart(part string) bool {
	return packagePathPart.MatchString(part) && part != "." && part != ".."
}

func PackagePathParts(path string) ([]string, error) {
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if !ValidPackagePart(part) {
			return nil, domain.InvalidInput("invalid package path")
		}
	}
	return parts, nil
}

func RepositoryURL(base string, repo domain.Repository) string {
	return strings.TrimRight(base, "/") + "/repository/" + url.PathEscape(repo.Name)
}

func ProtocolError(w http.ResponseWriter, err error) {
	if WritePolicyProblem(w, err) {
		return
	}
	if failure, ok := domain.AsError(err); ok {
		if failure.Code == domain.ErrCodeQuarantined {
			w.Header().Set("X-Arka-Error-Code", string(failure.Code))
		}
		http.Error(w, failure.Message, failure.Status)
		return
	}
	http.Error(w, "repository operation failed", http.StatusInternalServerError)
}

func ServePackageData(w http.ResponseWriter, r *http.Request, mediaType string, data []byte) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func ServePackageJSON(w http.ResponseWriter, r *http.Request, mediaType string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	ServePackageData(w, r, mediaType, data)
	return nil
}

// ReadAssetGuarded always uses the download view, even in maintenance contexts.
func ReadAssetGuarded(ctx context.Context, rt Runtime, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	if guarded, ok := rt.(interface {
		GetDownloadAsset(context.Context, domain.Repository, string) (domain.Asset, io.ReadCloser, error)
	}); ok {
		return guarded.GetDownloadAsset(ctx, repo, path)
	}
	asset, err := CheckDownloadAllowed(ctx, rt, repo, path)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	_, body, err := rt.GetAsset(ctx, repo, path)
	return asset, body, err
}

// CheckDownloadAllowed checks policy before returning asset metadata, without opening its blob.
func CheckDownloadAllowed(ctx context.Context, rt Runtime, repo domain.Repository, path string) (domain.Asset, error) {
	asset, err := rt.HeadAsset(ctx, repo, path)
	if err != nil {
		return domain.Asset{}, err
	}
	if guard, ok := rt.(DownloadGuard); ok {
		if err := guard.CheckDownload(ctx, repo, asset); err != nil {
			return domain.Asset{}, err
		}
	}
	return asset, nil
}

func ReadPackageMetadata(ctx context.Context, rt Runtime, repo domain.Repository, path string) ([]byte, error) {
	if repo.Type == domain.RepoTypeProxy {
		_, found, err := ResolveProxyAsset(ctx, rt, repo, path, ProxyCacheOptions{Mutable: true, MaxBytes: PackageMetadataLimit})
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, domain.NotFound("upstream metadata not found")
		}
	}
	return ReadStoredPackageMetadata(ctx, rt, repo, path)
}

func ReadStoredPackageMetadata(ctx context.Context, rt Runtime, repo domain.Repository, path string) ([]byte, error) {
	_, body, err := ReadAssetGuarded(ctx, rt, repo, path)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(http.MaxBytesReader(nil, body, PackageMetadataLimit))
}

func PackageMembers(ctx context.Context, rt Runtime, req ProtocolRequest) ([]domain.Repository, error) {
	if req.Repository.Type != domain.RepoTypeGroup {
		return []domain.Repository{req.Repository}, nil
	}
	return rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
}

func ResolvePackageDownload(ctx context.Context, rt Runtime, repo domain.Repository, path string, opts ProxyCacheOptions) (domain.Asset, error) {
	if repo.Type == domain.RepoTypeProxy {
		_, found, err := ResolveProxyAsset(ctx, rt, repo, path, opts)
		if err != nil {
			return domain.Asset{}, err
		}
		if !found {
			return domain.Asset{}, domain.NotFound("upstream package not found")
		}
	}
	return CheckDownloadAllowed(ctx, rt, repo, path)
}

func ServePackageDownload(w http.ResponseWriter, r *http.Request, rt Runtime, req ProtocolRequest, path string, opts ProxyCacheOptions) error {
	ctx := r.Context()
	members, err := PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	for _, member := range members {
		_, err := ResolvePackageDownload(ctx, rt, member, path, opts)
		if domain.IsCode(err, domain.ErrCodeNotFound) || (req.Repository.Type == domain.RepoTypeGroup && domain.IsCode(err, domain.ErrCodeForbidden)) {
			continue
		}
		if err != nil {
			return err
		}
		return ServeAsset(w, r, rt, member, path, ServeAssetOptions{AllowPresignRedirect: !opts.Mutable, ContentTypeOverride: opts.ContentType})
	}
	return domain.NotFound("package not found")
}

// SpoolPackage gives archive readers seeking access without holding a full package in memory.
func SpoolPackage(body io.Reader, maxBytes int64) (*os.File, int64, func(), error) {
	file, err := os.CreateTemp("", "arka-package-*")
	if err != nil {
		return nil, 0, nil, err
	}
	cleanup := func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}
	size, err := io.Copy(file, io.LimitReader(body, maxBytes+1))
	if err == nil && size > maxBytes {
		err = domain.InvalidInput("package exceeds the size limit")
	}
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		cleanup()
		return nil, 0, nil, err
	}
	return file, size, cleanup, nil
}

// PackageIndexVisible checks a referenced binary if it has been cached locally.
func PackageIndexVisible(ctx context.Context, rt Runtime, repo domain.Repository, path string) (bool, error) {
	_, err := CheckDownloadAllowed(ctx, rt, repo, path)
	if err == nil || (repo.Type == domain.RepoTypeProxy && domain.IsCode(err, domain.ErrCodeNotFound)) {
		return true, nil
	}
	if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeQuarantined) || domain.IsCode(err, domain.ErrCodeNotFound) {
		return false, nil
	}
	return false, err
}

func FetchPackageUpstream(ctx context.Context, rt Runtime, repo domain.Repository, path string, opts UpstreamFetchOptions) (*UpstreamResponse, error) {
	if smart, ok := rt.(interface {
		FetchUpstreamWithOptions(context.Context, domain.Repository, string, UpstreamFetchOptions) (*UpstreamResponse, error)
	}); ok {
		return smart.FetchUpstreamWithOptions(ctx, repo, path, opts)
	}
	return nil, domain.InvalidState("runtime does not support upstream protocol requests")
}

// ResolveUpstreamReference resolves references relative to the response that advertised them.
func ResolveUpstreamReference(base, reference string) string {
	origin, err := url.Parse(base)
	if err != nil {
		return reference
	}
	target, err := origin.Parse(reference)
	if err != nil {
		return reference
	}
	return target.String()
}

func WithRepositoryAssetLock(ctx context.Context, rt Runtime, repo domain.Repository, key string, mutate func(context.Context) error) error {
	if locker, ok := rt.(interface {
		WithRepositoryAssetLock(context.Context, domain.RepoID, string, func(context.Context) error) error
	}); ok {
		return locker.WithRepositoryAssetLock(ctx, repo.ID, key, mutate)
	}
	return mutate(ctx)
}

type protocolResourceScopes interface {
	ProtocolAssetContext(context.Context, domain.Repository, string) context.Context
	ProtocolDiscoveryContext(context.Context) context.Context
}

func ProtocolAssetContext(ctx context.Context, rt Runtime, repo domain.Repository, path string) context.Context {
	if scopes, ok := rt.(protocolResourceScopes); ok {
		return scopes.ProtocolAssetContext(ctx, repo, path)
	}
	return ctx
}

func ProtocolDiscoveryContext(ctx context.Context, rt Runtime) context.Context {
	if scopes, ok := rt.(protocolResourceScopes); ok {
		return scopes.ProtocolDiscoveryContext(ctx)
	}
	return ctx
}

// WithoutRoutingQuery makes an independently addressed asset use its own routing path.
func WithoutRoutingQuery(ctx context.Context, rt Runtime) context.Context {
	if router, ok := rt.(interface {
		WithoutRoutingQuery(context.Context) context.Context
	}); ok {
		return router.WithoutRoutingQuery(ctx)
	}
	return ctx
}
