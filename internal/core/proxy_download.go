package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	proxyDownloadModeHeader   = "X-Arka-Proxy-Download-Mode"
	proxyDownloadReasonHeader = "X-Arka-Proxy-Download-Reason"
)

func (k *Kernel) ServeProxyDownload(w http.ResponseWriter, r *http.Request, repo domain.Repository, path string, cacheOpts spi.ProxyCacheOptions, serveOpts spi.ServeAssetOptions) (bool, error) {
	ctx := r.Context()
	releaseWindow := ReleaseWindow(k, repo)
	reason := k.proxyBufferReason(ctx, r, repo, cacheOpts, releaseWindow.Minutes)
	started := false
	store := func(ctx context.Context, up *spi.UpstreamResponse) (domain.Asset, error) {
		if reason == "" {
			// Wait for the first body bytes before rechecking policy. A remote
			// server can send response headers long before sending any content.
			buf := make([]byte, 32<<10)
			n, readErr := up.Body.Read(buf)
			if readErr != nil && readErr != io.EOF {
				return domain.Asset{}, domain.UpstreamError("read proxy download", readErr)
			}
			var body io.Reader = bytes.NewReader(buf[:n])
			if readErr != io.EOF {
				body = io.MultiReader(body, up.Body)
			}
			current, err := k.store.GetRepository(ctx, repo.ID)
			if err != nil {
				return domain.Asset{}, err
			}
			if !current.Online || current.Upstream == nil || current.Upstream.URL != repo.Upstream.URL {
				return domain.Asset{}, domain.Conflict("proxy repository changed during download")
			}
			if k.RepositoryProxyPolicy(current).OutboundBlocked {
				return domain.Asset{}, blockedError()
			}
			current.GroupAncestors = repo.GroupAncestors
			releaseWindow = ReleaseWindow(k, current)
			reason = k.proxyBufferReason(ctx, r, current, cacheOpts, releaseWindow.Minutes)
			if encoding := up.Header.Get("Content-Encoding"); reason == "" && encoding != "" && encoding != "identity" {
				return domain.Asset{}, domain.UpstreamError("unsupported content encoding for proxy download", nil)
			}
			if reason == "" && n > 0 {
				if err := k.authorizeProxyPath(ctx, current, path); err != nil {
					return domain.Asset{}, err
				}
				return k.streamProxyResponse(ctx, w, current, path, cacheOpts, serveOpts, up, body, &started)
			}
			copy := *up
			copy.Body = io.NopCloser(body)
			up = &copy
		}
		return spi.StoreProxyResponse(ctx, k, repo, path, cacheOpts, up)
	}
	asset, found, err := k.resolveProxyAsset(ctx, repo, path, cacheOpts, store)
	if started {
		if err != nil || !found {
			// Headers and some bytes have already been flushed. Abort HTTP/1
			// framing or the HTTP/2 stream so a truncated body cannot look valid.
			panic(http.ErrAbortHandler)
		}
		if ctx.Err() == nil {
			_ = k.store.RecordAssetDownload(ctx, asset.ID)
		}
		return true, nil
	}
	if err != nil || !found {
		return false, err
	}
	w.Header().Set(proxyDownloadModeHeader, "buffered")
	if reason == "" {
		reason = "cached_or_coalesced"
	}
	w.Header().Set(proxyDownloadReasonHeader, reason)
	if releaseWindow.Minutes != 0 {
		// Opaque payloads have no verified release timestamp in this path.
		return true, releaseWindow.Check(path, time.Time{}, http.StatusServiceUnavailable)
	}
	return true, k.ServeAsset(w, r, repo, path, serveOpts)
}

func (k *Kernel) proxyBufferReason(ctx context.Context, r *http.Request, repo domain.Repository, opts spi.ProxyCacheOptions, releaseAge int) string {
	if repo.Type != domain.RepoTypeProxy || repo.Upstream == nil || !repo.Upstream.StreamingDownloadEnabled {
		return "streaming_disabled"
	}
	guard, ok := k.downloadGuard.(spi.UnbufferedDownloadGuard)
	if !ok {
		return "scan_gate_policy_unavailable"
	}
	if allow, err := guard.AllowUnbufferedDownload(ctx, repo); err != nil {
		return "scan_gate_policy_unavailable"
	} else if !allow {
		return "scan_gate_enforced"
	}
	if releaseAge != 0 {
		return "release_age_enforced"
	}
	if opts.Mutable || opts.MaxBytes > 0 || opts.InspectCoordinate != nil || opts.Fetch != nil {
		return "content_validation_required"
	}
	if r.Method != http.MethodGet {
		return "request_preconditions"
	}
	for _, header := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since", "If-Match", "If-Unmodified-Since"} {
		if r.Header.Get(header) != "" {
			return "request_preconditions"
		}
	}
	return ""
}

func (k *Kernel) streamProxyResponse(ctx context.Context, w http.ResponseWriter, repo domain.Repository, path string, opts spi.ProxyCacheOptions, serveOpts spi.ServeAssetOptions, up *spi.UpstreamResponse, body io.Reader, started *bool) (domain.Asset, error) {
	expected := opts.ExpectedSHA256
	if expected == "" {
		expected = up.ExpectedSHA256
	}
	if expected == "" {
		expected = up.Header.Get("X-Checksum-Sha256")
	}
	if expected != "" {
		if decoded, err := hex.DecodeString(expected); err != nil || len(decoded) != sha256.Size {
			return domain.Asset{}, domain.UpstreamError("invalid upstream SHA-256 checksum", err)
		}
	}
	file, err := os.CreateTemp("", "arka-proxy-download-*")
	if err != nil {
		return domain.Asset{}, domain.StorageError("create proxy download staging file", err)
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := ctx.Err(); err != nil {
		return domain.Asset{}, err
	}
	ct := up.ContentType
	if ct == "" {
		ct = opts.ContentType
	}
	spi.SetAssetHeaders(w.Header(), domain.Asset{ContentType: ct, SHA256: strings.ToLower(expected)}, serveOpts)
	w.Header().Set(proxyDownloadModeHeader, "streaming")
	w.Header().Del(proxyDownloadReasonHeader)
	// Chunked (or HTTP/2) framing is completed only after the upstream body
	// is verified and published, even when the upstream size is known.
	w.Header().Del("Content-Length")
	*started = true
	w.WriteHeader(http.StatusOK)
	hash := sha256.New()
	stream := io.TeeReader(body, io.MultiWriter(file, hash))
	n, err := io.Copy(flushingDownloadWriter{w: w, controller: http.NewResponseController(w)}, stream)
	if err != nil {
		return domain.Asset{}, domain.UpstreamError("stream proxy download", err)
	}
	if up.ContentLength >= 0 && n != up.ContentLength {
		return domain.Asset{}, domain.UpstreamError("upstream proxy download size did not match Content-Length", io.ErrUnexpectedEOF)
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if expected != "" && !strings.EqualFold(expected, actual) {
		return domain.Asset{}, domain.ChecksumMismatch("proxy download SHA-256 mismatch")
	}
	if err := ctx.Err(); err != nil {
		return domain.Asset{}, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, domain.StorageError("rewind proxy download staging file", err)
	}
	staged := *up
	staged.Body, staged.ExpectedSHA256 = file, actual
	return spi.StoreProxyResponse(ctx, k, repo, path, opts, &staged)
}

type flushingDownloadWriter struct {
	w          http.ResponseWriter
	controller *http.ResponseController
}

func (w flushingDownloadWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	if err == nil {
		err = w.controller.Flush()
	}
	return n, err
}
