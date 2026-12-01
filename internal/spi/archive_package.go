package spi

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

const PackageArchiveLimit = 256 << 20

// ZipPackageFile reads one regular metadata entry without extracting the archive.
func ZipPackageFile(src io.ReaderAt, size int64, match func(string) bool) ([]byte, error) {
	z, err := zip.NewReader(src, size)
	if err != nil {
		return nil, domain.InvalidInput("invalid ZIP package")
	}
	for _, f := range z.File {
		if f.Mode().IsRegular() && match(strings.TrimPrefix(f.Name, "./")) {
			r, err := f.Open()
			if err != nil {
				return nil, domain.InvalidInput("invalid ZIP entry")
			}
			defer r.Close()
			return ReadArchiveMetadata(r)
		}
	}
	return nil, nil
}

// GzipPackageFile scans a bounded decompressed tar stream for a regular entry.
func GzipPackageFile(src io.Reader, match func(string) bool) ([]byte, error) {
	gz, err := gzip.NewReader(src)
	if err != nil {
		return nil, domain.InvalidInput("invalid gzip package")
	}
	defer gz.Close()
	bounded := &io.LimitedReader{R: gz, N: 1 << 30}
	tr := tar.NewReader(bounded)
	for {
		h, err := tr.Next()
		if err == io.EOF && bounded.N > 0 {
			return nil, nil
		}
		if err != nil {
			return nil, domain.InvalidInput("invalid or oversized package tar")
		}
		if h.Typeflag == tar.TypeReg && match(strings.TrimPrefix(h.Name, "./")) {
			return ReadArchiveMetadata(tr)
		}
	}
}

func ReadArchiveMetadata(src io.Reader) ([]byte, error) {
	data, err := io.ReadAll(http.MaxBytesReader(nil, io.NopCloser(src), PackageMetadataLimit))
	if err != nil {
		return nil, domain.InvalidInput("invalid or oversized archive metadata")
	}
	return data, nil
}

type PackageCompanion struct {
	Path, ContentType string
	Data              []byte
	PreserveExisting  bool
}

// StorePackageArchive serializes immutable publications. A retry of the same
// bytes can finish writing companions after a partial publication.
func StorePackageArchive(ctx context.Context, rt Runtime, repo domain.Repository, path, mediaType, expected string, src io.ReadSeeker, coord *Coordinate, companions ...PackageCompanion) (domain.Asset, error) {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, err
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, src); err != nil {
		return domain.Asset{}, err
	}
	checksum := fmt.Sprintf("%x", digest.Sum(nil))
	if expected != "" && !strings.EqualFold(expected, checksum) {
		return domain.Asset{}, domain.ChecksumMismatch("package checksum mismatch")
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, err
	}
	var asset domain.Asset
	err := WithRepositoryAssetLock(ctx, rt, repo, path, func(ctx context.Context) error {
		var err error
		asset, err = rt.HeadAsset(ctx, repo, path)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			asset, err = rt.PutAsset(ctx, PutAssetRequest{Repository: repo, RelPath: path, ContentType: mediaType, Body: src, Coordinate: coord, ExpectedSHA256: checksum})
		}
		if err != nil {
			return err
		}
		if !strings.EqualFold(asset.SHA256, checksum) {
			return domain.Conflict("package version already exists")
		}
		for _, companion := range companions {
			existing, err := rt.HeadAsset(ctx, repo, companion.Path)
			if err == nil && (companion.PreserveExisting || existing.SHA256 == fmt.Sprintf("%x", sha256.Sum256(companion.Data))) {
				continue
			}
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
			_, err = rt.PutAsset(ctx, PutAssetRequest{Repository: repo, RelPath: companion.Path, ContentType: companion.ContentType, Body: bytes.NewReader(companion.Data), Coordinate: coord})
			if err != nil {
				return err
			}
		}
		return nil
	})
	return asset, err
}

// PackageMemberMiss reports when ordered member lookup can try the next
// repository. Quarantine stops binary and single-version lookups.
func PackageMemberMiss(err error, req ProtocolRequest) bool {
	return domain.IsCode(err, domain.ErrCodeNotFound) ||
		(req.Repository.Type == domain.RepoTypeGroup && domain.IsCode(err, domain.ErrCodeForbidden))
}

// PackageEntryVisible checks the group grant as well as authorizing the
// concrete member resource. Uncached proxy entries can be advertised after
// authorization. Quarantine is returned so the caller can suppress shadowed entries.
func PackageEntryVisible(ctx context.Context, rt Runtime, req ProtocolRequest, member domain.Repository, path string) (bool, error) {
	ctx = WithoutRoutingQuery(ctx, rt)
	if req.Repository.Type == domain.RepoTypeGroup {
		groupCtx := ProtocolAssetContext(ctx, rt, req.Repository, path)
		if err := rt.Authorize(groupCtx, req.Principal, req.Repository, domain.PermRead); err != nil {
			if domain.IsCode(err, domain.ErrCodeForbidden) {
				return false, nil
			}
			return false, err
		}
	}
	_, err := CheckDownloadAllowed(ctx, rt, member, path)
	if err == nil || (member.Type == domain.RepoTypeProxy && domain.IsCode(err, domain.ErrCodeNotFound)) {
		return true, nil
	}
	if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeNotFound) {
		return false, nil
	}
	return false, err
}

// ReindexPackageCompanions rebuilds missing metadata from guarded archives.
// A companion can be optional, such as an embedded manifest.
func ReindexPackageCompanions(ctx context.Context, rt Runtime, repo domain.Repository, prefix string, companionPath func(string) string, driver FormatDriver) (ReindexResult, error) {
	var result ReindexResult
	err := WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(asset domain.Asset) error {
		metadata := companionPath(asset.Path)
		if metadata == "" {
			return nil
		}
		result.ArtifactsIndexed++
		if _, err := rt.HeadAsset(ctx, repo, metadata); !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
		verified, body, err := ReadAssetGuarded(ctx, rt, repo, asset.Path)
		if domain.IsCode(err, domain.ErrCodeQuarantined) || domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		defer body.Close()
		if _, err := driver.ImportAsset(ctx, rt, repo, asset.Path, verified.ContentType, body, verified.SHA256); err != nil {
			return err
		}
		if _, err := rt.HeadAsset(ctx, repo, metadata); err == nil {
			result.MetadataUpdated++
		} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
		return nil
	})
	result.Detail = "Restored missing metadata for the live package index"
	return result, err
}
