package core

import (
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/spi"
)

// PresignConfig controls optional RustFS / S3 302 presigned download offloading.
type PresignConfig struct {
	Enabled  bool
	TTL      time.Duration
	MinBytes int64
}

type presignAuditDetail struct {
	Repository string `json:"repository"`
	Format     string `json:"format"`
	Path       string `json:"path"`
	SizeBytes  int64  `json:"sizeBytes"`
	SHA256     string `json:"sha256"`
}

// ServeAsset implements spi.AssetServerRuntime:
// - Conditional If-None-Match -> 304 Not Modified (checked before opening storage or redirecting)
// - HEAD -> 200 OK with Content-Length, ETag, Accept-Ranges, Checksums
// - Optional RustFS / S3 302 Presigned Download Offloading when enabled & opted-in
// - HTTP Range -> 206 Partial Content / 416 Range Not Satisfiable via RangeBlobStore or ReadSeeker
// - Standard streaming 200 OK fallback
func (k *Kernel) ServeAsset(w http.ResponseWriter, r *http.Request, repo domain.Repository, relPath string, opts spi.ServeAssetOptions) error {
	ctx, end := k.tracer.StartSpan(r.Context(), "kernel.serve_asset",
		observability.SpanAttr{Key: "repo.name", Value: repo.Name},
		observability.SpanAttr{Key: "repo.format", Value: repo.Format},
	)
	var spanErr error
	defer func() { end(spanErr) }()

	asset, err := k.HeadAsset(ctx, repo, relPath)
	if err != nil {
		spanErr = err
		return err
	}

	if err := opts.CheckAssetDigest(asset); err != nil {
		spanErr = err
		return err
	}

	recordDownload := func() {
		if r.Method == http.MethodGet && ctx.Err() == nil {
			_ = k.store.RecordAssetDownload(ctx, asset.ID)
		}
	}

	delivery := spi.DownloadDelivery{AllowPresign: k.downloadGuard == nil}
	if k.downloadGuard != nil {
		if guard, ok := k.downloadGuard.(spi.DownloadDeliveryGuard); ok {
			delivery, err = guard.CheckDownloadDelivery(ctx, repo, asset)
		} else {
			err = k.downloadGuard.CheckDownload(ctx, repo, asset)
		}
		if err != nil {
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				w.Header().Set("X-Arka-Error-Code", string(domain.ErrCodeQuarantined))
			}
			spanErr = err
			return err
		}
	}
	headers := make(http.Header)
	etag := spi.SetAssetHeaders(headers, asset, opts)
	if delivery.NoStore {
		headers.Set("Cache-Control", "private, no-store")
	}

	// 1. Conditional request check (304 Not Modified) — zero storage round-trips.
	if spi.ETagMatches(strings.Join(r.Header.Values("If-None-Match"), ","), etag) {
		maps.Copy(w.Header(), headers)
		w.WriteHeader(http.StatusNotModified)
		return nil
	}

	// 2. HEAD returns metadata headers only.
	if r.Method == http.MethodHead {
		maps.Copy(w.Header(), headers)
		w.Header().Set("Content-Length", strconv.FormatInt(asset.SizeBytes, 10))
		w.WriteHeader(http.StatusOK)
		return nil
	}

	// 3. Validate any Range header before deciding redirect vs direct range streaming.
	br, hasRange, satisfiable := spi.RequestByteRange(r, asset, etag)
	if hasRange && !satisfiable {
		maps.Copy(w.Header(), headers)
		opts.WriteUnsatisfiableRange(w, asset.SizeBytes)
		return nil
	}

	blob, err := k.blobStoreEntry(ctx, repo.PoolID)
	if err != nil {
		spanErr = err
		return err
	}

	bs := blob.store
	if r.Method == http.MethodGet && r.Header.Get("Range") == "" && auth.IsTrustedProxy(ctx) &&
		auth.PrincipalFrom(ctx).Authenticated && auth.HasResourceScope(ctx) && blob.redirect != nil {
		if disposition := offloadDisposition(headers, asset.Path); disposition != "" {
			if header, value, ok := blob.redirect.InternalRedirect(asset.ObjectKey()); ok {
				maps.Copy(w.Header(), headers)
				w.Header().Set("Content-Disposition", disposition)
				w.Header().Set("Cache-Control", "private, no-store")
				w.Header().Set(header, value)
				w.WriteHeader(http.StatusOK)
				recordDownload()
				return nil
			}
		}
	}
	// 4. Optional RustFS / S3 302 presigned download offloading.
	// Serve range and If-Range requests here, where Arka's validators apply.
	// A same-origin browser fetch cannot follow an off-site signed URL under Console CSP.
	if r.Header.Get("X-Arka-Download") != "stream" && !hasRange && r.Header.Get("Range") == "" && opts.AllowPresignRedirect && k.presign.Enabled && delivery.AllowPresign && asset.SizeBytes >= k.presign.MinBytes {
		if presigner, ok := bs.(spi.PresignableBlobStore); ok {
			ttl := k.presign.TTL
			if ttl <= 0 {
				ttl = 5 * time.Minute
			}
			presignedURL, presignErr := presigner.PresignGet(ctx, asset.ObjectKey(), ttl)
			if presignErr == nil && presignedURL != "" {
				k.metrics.RecordPresignRedirect(repo.Format)
				k.emit(ctx, auth.PrincipalFrom(ctx), "asset.download.presign", "asset", asset.ID.String(), "success", presignAuditDetail{
					Repository: repo.Name,
					Format:     repo.Format,
					Path:       asset.Path,
					SizeBytes:  asset.SizeBytes,
					SHA256:     asset.SHA256,
				}, repo)
				maps.Copy(w.Header(), headers)
				w.Header().Set("Location", presignedURL)
				w.Header().Set("Cache-Control", "private, no-store")
				w.Header().Set("X-Arka-Offload", "presign")
				w.WriteHeader(http.StatusFound)
				recordDownload()
				return nil
			}
		}
	}

	// 5. Partial byte-range streaming (206 Partial Content).
	if hasRange {
		var rc io.ReadCloser
		if rbs, ok := bs.(spi.RangeBlobStore); ok {
			rc, err = rbs.OpenRange(ctx, asset.ObjectKey(), br.Start, br.End)
		} else {
			rc, err = bs.Open(ctx, asset.ObjectKey())
			if err == nil {
				if seeker, ok := rc.(io.ReadSeeker); ok {
					if _, seekErr := seeker.Seek(br.Start, io.SeekStart); seekErr != nil {
						_ = rc.Close()
						err = seekErr
					}
				} else if br.Start > 0 {
					if _, skipErr := io.CopyN(io.Discard, rc, br.Start); skipErr != nil {
						_ = rc.Close()
						err = skipErr
					}
				}
			}
		}
		if err != nil {
			spanErr = domain.StorageError("open blob range stream", err)
			return spanErr
		}
		defer rc.Close()

		maps.Copy(w.Header(), headers)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", br.Start, br.End, asset.SizeBytes))
		w.Header().Set("Content-Length", strconv.FormatInt(br.Length(), 10))
		w.WriteHeader(http.StatusPartialContent)
		if _, err := io.CopyN(w, rc, br.Length()); err == nil {
			recordDownload()
		}
		return nil
	}

	// 6. Standard full blob stream (200 OK).
	rc, err := bs.Open(ctx, asset.ObjectKey())
	if err != nil {
		spanErr = domain.StorageError("open blob stream", err)
		return spanErr
	}
	defer rc.Close()

	maps.Copy(w.Header(), headers)
	w.Header().Set("Content-Length", strconv.FormatInt(asset.SizeBytes, 10))
	w.WriteHeader(http.StatusOK)
	if n, err := io.Copy(w, rc); err == nil && n == asset.SizeBytes {
		recordDownload()
	}
	return nil
}

func offloadDisposition(headers http.Header, assetPath string) string {
	disposition := headers.Get("Content-Disposition")
	if disposition == "" {
		// Reverse proxies may drop the CSP sandbox on internal redirects.
		return mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(assetPath)})
	}
	if typ, _, err := mime.ParseMediaType(disposition); err == nil && typ == "attachment" {
		return disposition
	}
	return ""
}
