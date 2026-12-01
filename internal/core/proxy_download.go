package core

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	proxyDownloadModeHeader   = "X-Arka-Proxy-Download-Mode"
	proxyDownloadReasonHeader = "X-Arka-Proxy-Download-Reason"
	proxyDownloadWriteTimeout = 30 * time.Second
)

// Only the initiating request reads progressive bytes. Other callers wait for
// the cache publication and apply their own normal download policy.
type proxyDownload struct {
	w            http.ResponseWriter
	opts         spi.ServeAssetOptions
	canStream    bool
	started      bool
	writeTimeout time.Duration

	// The worker may update the buffering decision before publishing its result.
	reason        string
	releaseWindow ReleaseAge

	mu          sync.Mutex
	changed     chan struct{}
	file        *os.File
	asset       domain.Asset
	size        int64
	stagingDone bool
	readerDone  bool
}

func (k *Kernel) ServeProxyDownload(w http.ResponseWriter, r *http.Request, repo domain.Repository, path string, cacheOpts spi.ProxyCacheOptions, serveOpts spi.ServeAssetOptions) (bool, error) {
	return k.serveProxyDownload(w, r, repo, path, cacheOpts, serveOpts, proxyDownloadWriteTimeout)
}

func (k *Kernel) serveProxyDownload(w http.ResponseWriter, r *http.Request, repo domain.Repository, path string, cacheOpts spi.ProxyCacheOptions, serveOpts spi.ServeAssetOptions, writeTimeout time.Duration) (bool, error) {
	ctx := r.Context()
	releaseWindow := ReleaseWindow(k, repo)
	reason := k.proxyBufferReason(ctx, r, repo, cacheOpts, releaseWindow.Minutes)
	if reason == "" && http.NewResponseController(w).SetWriteDeadline(time.Time{}) != nil {
		reason = "write_deadline_unavailable"
	}
	download := &proxyDownload{
		w: w, opts: serveOpts, canStream: reason == "", writeTimeout: writeTimeout,
		reason: reason, releaseWindow: releaseWindow, changed: make(chan struct{}, 1),
	}
	defer download.detach()
	asset, found, err := k.resolveProxyAsset(ctx, repo, path, cacheOpts, download)
	if download.started {
		if err != nil || !found {
			// Abort framing so an incomplete or unverified body cannot look valid.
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
	reason = download.reason
	if reason == "" {
		reason = "cached_or_coalesced"
	}
	w.Header().Set(proxyDownloadReasonHeader, reason)
	if download.releaseWindow.Minutes != 0 {
		// Opaque payloads have no verified release timestamp in this path.
		return true, download.releaseWindow.Check(path, time.Time{}, http.StatusServiceUnavailable)
	}
	return true, k.ServeAsset(w, r, repo, path, serveOpts)
}

func (k *Kernel) stageProxyResponse(ctx context.Context, repo domain.Repository, path string, opts spi.ProxyCacheOptions, up *spi.UpstreamResponse, download *proxyDownload) (domain.Asset, error) {
	// Do not authorize streaming until the upstream starts delivering content.
	body := bufio.NewReaderSize(up.Body, 32<<10)
	_, peekErr := body.Peek(1)
	if peekErr != nil && peekErr != io.EOF {
		return domain.Asset{}, domain.UpstreamError("read proxy download", peekErr)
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
	download.releaseWindow = ReleaseWindow(k, current)
	download.reason = k.proxyStreamPolicyReason(ctx, current, download.releaseWindow.Minutes)
	if encoding := up.Header.Get("Content-Encoding"); download.reason == "" && encoding != "" && encoding != "identity" {
		return domain.Asset{}, domain.UpstreamError("unsupported content encoding for proxy download", nil)
	}
	if download.reason != "" || peekErr == io.EOF {
		buffered := *up
		buffered.Body = io.NopCloser(body)
		return spi.StoreProxyResponse(ctx, k, repo, path, opts, &buffered)
	}
	if err := k.authorizeProxyPath(ctx, current, path); err != nil {
		return domain.Asset{}, err
	}
	return k.stageProgressiveDownload(ctx, current, path, opts, up, body, download)
}

func (k *Kernel) proxyBufferReason(ctx context.Context, r *http.Request, repo domain.Repository, opts spi.ProxyCacheOptions, releaseAge int) string {
	if reason := k.proxyStreamPolicyReason(ctx, repo, releaseAge); reason != "" {
		return reason
	}
	if opts.Mutable || opts.MaxBytes > 0 || opts.InspectCoordinate != nil || opts.PreparePayload != nil || opts.Fetch != nil {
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

func (k *Kernel) proxyStreamPolicyReason(ctx context.Context, repo domain.Repository, releaseAge int) string {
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
	return ""
}

func (k *Kernel) stageProgressiveDownload(ctx context.Context, repo domain.Repository, path string, opts spi.ProxyCacheOptions, up *spi.UpstreamResponse, body io.Reader, download *proxyDownload) (domain.Asset, error) {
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
	ct := up.ContentType
	if ct == "" {
		ct = opts.ContentType
	}
	download.mu.Lock()
	download.file = file
	download.asset = domain.Asset{ContentType: ct, SHA256: strings.ToLower(expected)}
	download.mu.Unlock()
	defer download.finishStaging()

	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(download, hash), body)
	if err != nil {
		return domain.Asset{}, domain.UpstreamError("stage proxy download", err)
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
	staged := *up
	staged.Body = io.NopCloser(io.NewSectionReader(file, 0, n))
	staged.ExpectedSHA256 = actual
	return spi.StoreProxyResponse(ctx, k, repo, path, opts, &staged)
}

// Write makes staged bytes readable without waiting for any downstream writer.
func (d *proxyDownload) Write(p []byte) (int, error) {
	n, err := d.file.Write(p)
	if n > 0 {
		d.mu.Lock()
		d.size += int64(n)
		d.mu.Unlock()
		select {
		case d.changed <- struct{}{}:
		default:
		}
	}
	return n, err
}

func (d *proxyDownload) serve(ctx context.Context, done <-chan struct{}) error {
	writer := flushingDownloadWriter{w: d.w, controller: http.NewResponseController(d.w), timeout: d.writeTimeout}
	var buf []byte
	var sent int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		d.mu.Lock()
		file, asset, size := d.file, d.asset, d.size
		d.mu.Unlock()
		if size > sent {
			if !d.started {
				buf = make([]byte, 32<<10)
				spi.SetAssetHeaders(d.w.Header(), asset, d.opts)
				d.w.Header().Set(proxyDownloadModeHeader, "streaming")
				d.w.Header().Del(proxyDownloadReasonHeader)
				// Complete HTTP framing only after verification and publication.
				d.w.Header().Del("Content-Length")
				d.started = true
				d.w.WriteHeader(http.StatusOK)
			}
			n, err := io.CopyBuffer(writer, io.NewSectionReader(file, sent, size-sent), buf)
			if err != nil {
				return err
			}
			sent += n
		}
		if done == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-d.changed:
		case <-done:
			// Read the final snapshot even if completion won the select.
			done = nil
		}
	}
}

func (d *proxyDownload) detach() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.readerDone = true
	d.removeStagingFile()
}

func (d *proxyDownload) finishStaging() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stagingDone = true
	d.removeStagingFile()
}

func (d *proxyDownload) removeStagingFile() {
	if d.readerDone && d.stagingDone {
		_ = d.file.Close()
		_ = os.Remove(d.file.Name())
	}
}

type flushingDownloadWriter struct {
	w          http.ResponseWriter
	controller *http.ResponseController
	timeout    time.Duration
}

func (w flushingDownloadWriter) Write(p []byte) (int, error) {
	if err := w.controller.SetWriteDeadline(time.Now().Add(w.timeout)); err != nil {
		return 0, err
	}
	// Waiting for later upstream bytes must not consume the next write's budget.
	defer w.controller.SetWriteDeadline(time.Time{})
	n, err := w.w.Write(p)
	if err == nil {
		err = w.controller.Flush()
	}
	return n, err
}
