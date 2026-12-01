package spi

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

// ByteRange represents an inclusive HTTP byte range [Start, End] within an asset of known size.
type ByteRange struct {
	Start int64
	End   int64
}

func (br ByteRange) Length() int64 {
	return br.End - br.Start + 1
}

// ParseSingleByteRange parses an HTTP Range header (RFC 9110 §14.1.2) for a single byte range.
// Returns (range, hasRange, satisfiable). Multi-range headers are ignored (hasRange=false -> serve 200)
// per RFC 9110 fallback rules.
func ParseSingleByteRange(header string, size int64) (ByteRange, bool, bool) {
	header = strings.TrimSpace(header)
	if header == "" {
		return ByteRange{}, false, true
	}
	unit, spec, ok := strings.Cut(header, "=")
	if !ok || !strings.EqualFold(unit, "bytes") {
		return ByteRange{}, false, true
	}
	spec = strings.TrimSpace(spec)
	if spec == "" || strings.Contains(spec, ",") {
		// Multi-range or empty spec falls back to full 200 response cleanly.
		return ByteRange{}, false, true
	}
	if size <= 0 {
		return ByteRange{}, true, false
	}
	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return ByteRange{}, true, false
	}
	startStr := strings.TrimSpace(spec[:dash])
	endStr := strings.TrimSpace(spec[dash+1:])

	// Suffix range: bytes=-N (last N bytes)
	if startStr == "" {
		suffix, ok := parseRangeOffset(endStr)
		if !ok || suffix == 0 {
			return ByteRange{}, true, false
		}
		if suffix >= size {
			return ByteRange{Start: 0, End: size - 1}, true, true
		}
		return ByteRange{Start: size - suffix, End: size - 1}, true, true
	}

	start, ok := parseRangeOffset(startStr)
	if !ok || start >= size {
		return ByteRange{}, true, false
	}
	if endStr == "" {
		return ByteRange{Start: start, End: size - 1}, true, true
	}
	end, ok := parseRangeOffset(endStr)
	if !ok || end < start {
		return ByteRange{}, true, false
	}
	if end >= size {
		end = size - 1
	}
	return ByteRange{Start: start, End: end}, true, true
}

func parseRangeOffset(raw string) (int64, bool) {
	if raw == "" {
		return 0, false
	}
	const maxOffset int64 = 1<<63 - 1
	var offset int64
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false
		}
		digit := int64(c - '0')
		if offset > (maxOffset-digit)/10 {
			offset = maxOffset
		} else {
			offset = offset*10 + digit
		}
	}
	return offset, true
}

// ETagMatches evaluates RFC 9110 If-None-Match weak comparison against a quoted entity tag.
func ETagMatches(ifNoneMatch, etag string) bool {
	ifNoneMatch = strings.TrimSpace(ifNoneMatch)
	if ifNoneMatch == "*" {
		return true
	}
	target, rest := scanETag(etag)
	if target == "" || strings.TrimSpace(rest) != "" {
		return false
	}
	for ifNoneMatch != "" {
		ifNoneMatch = strings.TrimLeft(ifNoneMatch, ", \t")
		candidate, rest := scanETag(ifNoneMatch)
		if candidate == "" {
			return false
		}
		ifNoneMatch = strings.TrimSpace(rest)
		if ifNoneMatch != "" && ifNoneMatch[0] != ',' {
			return false
		}
		if candidate == target {
			return true
		}
	}
	return false
}

func scanETag(value string) (string, string) {
	value = strings.TrimPrefix(strings.TrimSpace(value), "W/")
	if len(value) < 2 || value[0] != '"' {
		return "", ""
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if c == '"' {
			return value[:i+1], value[i+1:]
		}
		if c < 0x21 || c == 0x7f {
			return "", ""
		}
	}
	return "", ""
}

// RequestByteRange applies If-Range before evaluating a single byte range.
func RequestByteRange(r *http.Request, asset domain.Asset, etag string) (ByteRange, bool, bool) {
	if validator := strings.TrimSpace(r.Header.Get("If-Range")); validator != "" {
		matches := etag != "" && etag[0] == '"' && validator == etag
		if date, err := http.ParseTime(validator); err == nil && !asset.UpdatedAt.IsZero() {
			matches = asset.UpdatedAt.UTC().Format(http.TimeFormat) == date.UTC().Format(http.TimeFormat)
		}
		if !matches {
			return ByteRange{}, false, true
		}
	}
	return ParseSingleByteRange(r.Header.Get("Range"), asset.SizeBytes)
}

// ApplyAssetHeaders writes canonical Arka asset metadata headers before status write.
func ApplyAssetHeaders(w http.ResponseWriter, asset domain.Asset, opts ServeAssetOptions) string {
	return SetAssetHeaders(w.Header(), asset, opts)
}

// SetAssetHeaders prepares asset metadata headers without modifying the response writer.
func SetAssetHeaders(headers http.Header, asset domain.Asset, opts ServeAssetOptions) string {
	ct := opts.ContentTypeOverride
	if ct == "" {
		ct = asset.ContentType
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	headers.Set("Content-Type", ct)
	headers.Set("Accept-Ranges", "bytes")
	if asset.SHA256 != "" {
		headers.Set("ETag", fmt.Sprintf(`"%s"`, asset.SHA256))
		headers.Set("X-Checksum-Sha256", asset.SHA256)
	}
	if asset.SHA1 != "" {
		headers.Set("X-Checksum-Sha1", asset.SHA1)
	}
	if asset.MD5 != "" {
		headers.Set("X-Checksum-Md5", asset.MD5)
	}
	if !asset.UpdatedAt.IsZero() {
		headers.Set("Last-Modified", asset.UpdatedAt.UTC().Format(http.TimeFormat))
	}
	if opts.CacheControl != "" {
		headers.Set("Cache-Control", opts.CacheControl)
	}
	for k, vals := range opts.ExtraHeaders {
		if len(vals) > 0 {
			headers[http.CanonicalHeaderKey(k)] = vals
		}
	}
	if opts.AssetHeaders != nil {
		opts.AssetHeaders(headers, asset)
	}
	return headers.Get("ETag")
}

// WriteUnsatisfiableRange writes the required Content-Range and the format's 416 response.
func (opts ServeAssetOptions) WriteUnsatisfiableRange(w http.ResponseWriter, size int64) {
	w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
	if opts.RangeError != nil {
		opts.RangeError(w)
		return
	}
	w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
}

// CheckAssetDigest rejects a snapshot that differs from the caller's expected content.
func (opts ServeAssetOptions) CheckAssetDigest(asset domain.Asset) error {
	if opts.ExpectedSHA256 != "" && !strings.EqualFold(opts.ExpectedSHA256, asset.SHA256) {
		return domain.ChecksumMismatch("asset differs from the expected SHA-256")
	}
	return nil
}

// ServeAsset serves an asset via rt.ServeAsset if supported by the runtime (enabling RustFS 302
// presign offloading, storage-level Range reads, and metrics), or falls back cleanly with full
// ETag/304 and Range/206 support over HeadAsset/GetAsset.
func ServeAsset(w http.ResponseWriter, r *http.Request, rt Runtime, repo domain.Repository, relPath string, opts ServeAssetOptions) error {
	if srv, ok := rt.(AssetServerRuntime); ok {
		return srv.ServeAsset(w, r, repo, relPath, opts)
	}

	asset, err := CheckDownloadAllowed(r.Context(), rt, repo, relPath)
	if err != nil {
		return err
	}
	if err := opts.CheckAssetDigest(asset); err != nil {
		return err
	}
	headers := make(http.Header)
	etag := SetAssetHeaders(headers, asset, opts)
	if ETagMatches(strings.Join(r.Header.Values("If-None-Match"), ","), etag) {
		maps.Copy(w.Header(), headers)
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	if r.Method == http.MethodHead {
		maps.Copy(w.Header(), headers)
		w.Header().Set("Content-Length", strconv.FormatInt(asset.SizeBytes, 10))
		w.WriteHeader(http.StatusOK)
		return nil
	}

	br, hasRange, satisfiable := RequestByteRange(r, asset, etag)
	if hasRange && !satisfiable {
		maps.Copy(w.Header(), headers)
		opts.WriteUnsatisfiableRange(w, asset.SizeBytes)
		return nil
	}

	opened, rc, err := rt.GetAsset(r.Context(), repo, relPath)
	if err != nil {
		return err
	}
	defer rc.Close()
	if err := opts.CheckAssetDigest(opened); err != nil {
		return err
	}

	if hasRange {
		if seeker, ok := rc.(io.ReadSeeker); ok {
			if _, err := seeker.Seek(br.Start, io.SeekStart); err != nil {
				return err
			}
		} else if br.Start > 0 {
			if _, err := io.CopyN(io.Discard, rc, br.Start); err != nil {
				return err
			}
		}
		maps.Copy(w.Header(), headers)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", br.Start, br.End, asset.SizeBytes))
		w.Header().Set("Content-Length", strconv.FormatInt(br.Length(), 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.CopyN(w, rc, br.Length())
		return nil
	}

	maps.Copy(w.Header(), headers)
	w.Header().Set("Content-Length", strconv.FormatInt(asset.SizeBytes, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
	return nil
}

// ResolveProxyAsset resolves a proxy asset using SmartProxyRuntime when available (singleflight,
// negative caching, split metadata/artifact TTL, conditional ETag revalidation), falling back
// cleanly to HeadAsset -> FetchUpstream -> PutAsset on minimal test runtimes.
func ResolveProxyAsset(ctx context.Context, rt Runtime, repo domain.Repository, relPath string, opts ProxyCacheOptions) (domain.Asset, bool, error) {
	if smart, ok := rt.(SmartProxyRuntime); ok {
		return smart.ResolveProxyAsset(ctx, repo, relPath, opts)
	}

	if asset, err := rt.HeadAsset(ctx, repo, relPath); err == nil {
		return asset, true, nil
	}
	up, err := FetchProxyUpstream(relPath, opts, func(path string) (*UpstreamResponse, error) {
		if opts.Fetch != nil {
			return opts.Fetch(ctx, repo, path)
		}
		if len(opts.Headers) > 0 {
			if smart, ok := rt.(SmartProxyRuntime); ok {
				return smart.FetchUpstreamWithOptions(ctx, repo, path, UpstreamFetchOptions{Headers: opts.Headers})
			}
		}
		return rt.FetchUpstream(ctx, repo, path)
	})
	if err != nil {
		return domain.Asset{}, false, err
	}
	defer up.Body.Close()
	if up.StatusCode != http.StatusOK {
		return domain.Asset{}, false, nil
	}
	asset, err := StoreProxyResponse(ctx, rt, repo, relPath, opts, up)
	return asset, err == nil, err
}

// ServeProxyDownload is reserved for opaque payloads that may stream. Metadata
// keeps using ResolveProxyAsset with its normal pre-delivery validation.
func ServeProxyDownload(w http.ResponseWriter, r *http.Request, rt Runtime, repo domain.Repository, relPath string, cacheOpts ProxyCacheOptions, serveOpts ServeAssetOptions) (bool, error) {
	if streamer, ok := rt.(ProxyDownloadRuntime); ok {
		return streamer.ServeProxyDownload(w, r, repo, relPath, cacheOpts, serveOpts)
	}
	if _, found, err := ResolveProxyAsset(r.Context(), rt, repo, relPath, cacheOpts); !found || err != nil {
		return false, err
	}
	return true, ServeAsset(w, r, rt, repo, relPath, serveOpts)
}

// FetchProxyUpstream tries the driver's upstream layouts in order.
func FetchProxyUpstream(relPath string, opts ProxyCacheOptions, fetch func(string) (*UpstreamResponse, error)) (*UpstreamResponse, error) {
	paths := opts.UpstreamPaths
	if len(paths) == 0 {
		return fetch(relPath)
	}
	for _, path := range paths[:len(paths)-1] {
		up, err := fetch(path)
		if err == nil && (up.StatusCode == http.StatusOK || up.StatusCode == http.StatusNotModified) {
			return up, err
		}
		if up != nil && up.Body != nil {
			_ = up.Body.Close()
		}
	}
	return fetch(paths[len(paths)-1])
}

// StoreProxyResponse stores upstream bytes and applies the driver's payload constraints.
func StoreProxyResponse(ctx context.Context, rt Runtime, repo domain.Repository, relPath string, opts ProxyCacheOptions, up *UpstreamResponse) (domain.Asset, error) {
	ct := up.ContentType
	if ct == "" {
		ct = opts.ContentType
	}
	var body io.Reader = up.Body
	if opts.MaxBytes > 0 {
		body = http.MaxBytesReader(nil, up.Body, opts.MaxBytes)
	}
	if opts.PreparePayload != nil {
		var err error
		ct, body, err = opts.PreparePayload(ct, body)
		if err != nil {
			return domain.Asset{}, err
		}
	}
	coord := opts.Coordinate
	if opts.InspectCoordinate != nil {
		if opts.MaxBytes <= 0 {
			return domain.Asset{}, domain.InvalidInput("proxy coordinate inspection requires a payload limit")
		}
		raw, err := io.ReadAll(body)
		if err != nil {
			return domain.Asset{}, err
		}
		if inspected := opts.InspectCoordinate(raw); inspected != nil {
			coord = inspected
		}
		body = bytes.NewReader(raw)
	}
	expectedSHA256 := opts.ExpectedSHA256
	if expectedSHA256 == "" {
		expectedSHA256 = up.ExpectedSHA256
	}
	return rt.PutAsset(ctx, PutAssetRequest{
		Repository:     repo,
		RelPath:        relPath,
		ContentType:    ct,
		Body:           body,
		Coordinate:     coord,
		ExpectedSHA256: expectedSHA256,
		UpstreamETag:   up.ETag,
		IsProxyCache:   true,
	})
}

// ReadProxyAsset resolves an upstream asset before reading its cached bytes for format-specific processing.
// Enforces download quarantine guard whenever available so cached metadata/assets cannot bypass member policies.
func ReadProxyAsset(ctx context.Context, rt Runtime, repo domain.Repository, relPath string, opts ProxyCacheOptions) ([]byte, error) {
	return ReadProxyDownload(ctx, rt, repo, relPath, opts)
}

// ReadProxyDownload reads a cached upstream response that is returned directly to a client.
func ReadProxyDownload(ctx context.Context, rt Runtime, repo domain.Repository, relPath string, opts ProxyCacheOptions) ([]byte, error) {
	read := rt.GetAsset
	if guarded, ok := rt.(interface {
		GetDownloadAsset(context.Context, domain.Repository, string) (domain.Asset, io.ReadCloser, error)
	}); ok {
		read = guarded.GetDownloadAsset
	}
	return readProxyAsset(ctx, rt, repo, relPath, opts, read)
}

func readProxyAsset(ctx context.Context, rt Runtime, repo domain.Repository, relPath string, opts ProxyCacheOptions,
	read func(context.Context, domain.Repository, string) (domain.Asset, io.ReadCloser, error)) ([]byte, error) {
	_, found, err := ResolveProxyAsset(ctx, rt, repo, relPath, opts)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, domain.NotFound("upstream asset not found")
	}
	_, rc, err := read(ctx, repo, relPath)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if opts.MaxBytes > 0 {
		return io.ReadAll(http.MaxBytesReader(nil, rc, opts.MaxBytes))
	}
	return io.ReadAll(rc)
}
