package s3

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/spi"
)

const (
	defaultMultipartThreshold int64 = 32 << 20 // 32 MiB
	defaultPartSize           int64 = 16 << 20 // 16 MiB (S3 minimum is 5 MiB)
)

// Config configures an S3-compatible BlobStore (RustFS, AWS S3, MinIO, Ceph RGW).
type Config struct {
	AuthMode             string `json:"authMode,omitempty"`
	Endpoint             string `json:"endpoint"`
	PublicEndpoint       string `json:"publicEndpoint,omitempty"` // Optional external endpoint used for 302 presigned GET URLs
	Region               string `json:"region"`
	Bucket               string `json:"bucket"`
	AccessKey            string `json:"accessKey,omitempty"`
	SecretKey            string `json:"secretKey,omitempty"`
	PathStyle            bool   `json:"pathStyle"`
	AutoCreateBucket     *bool  `json:"autoCreateBucket,omitempty"`
	MultipartThreshold   int64  `json:"multipartThreshold,omitempty"`
	PartSize             int64  `json:"partSize,omitempty"`
	MultipartConcurrency int    `json:"multipartConcurrency,omitempty"`
}

// Store implements spi.BlobStore, spi.PresignableBlobStore, and spi.RangeBlobStore against any
// S3-compatible API (primarily RustFS) using AWS SigV4 signing.
type Store struct {
	cfg                Config
	credentials        *signingCredentials
	baseURL            *url.URL
	publicBaseURL      *url.URL
	client             *http.Client
	multipartThreshold int64
	partSize           int64
	partSlots          chan struct{}
}

var (
	_ spi.BlobStore            = (*Store)(nil)
	_ spi.PresignableBlobStore = (*Store)(nil)
	_ spi.RangeBlobStore       = (*Store)(nil)
)

// Factory builds an S3 BlobStore from JSON storage-pool configuration and ensures the target
// bucket exists when AutoCreateBucket is enabled (default: true).
func Factory(ctx context.Context, raw json.RawMessage) (spi.BlobStore, error) {
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("invalid s3 storage config: %w", err)
	}
	store, err := newStore(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if cfg.AutoCreateBucket == nil || *cfg.AutoCreateBucket {
		if err := store.EnsureBucket(ctx); err != nil {
			return nil, fmt.Errorf("ensure s3 bucket %q: %w", cfg.Bucket, err)
		}
	}
	return store, nil
}

func New(cfg Config) (*Store, error) {
	return newStore(context.Background(), cfg)
}

func newStore(ctx context.Context, cfg Config) (*Store, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return nil, fmt.Errorf("s3 config requires endpoint and bucket")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	cfg.Endpoint = strings.TrimRight(cfg.Endpoint, "/")
	parsed, err := url.Parse(cfg.Endpoint)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid s3 endpoint %q", cfg.Endpoint)
	}
	publicBase := parsed
	if strings.TrimSpace(cfg.PublicEndpoint) != "" {
		cfg.PublicEndpoint = strings.TrimRight(strings.TrimSpace(cfg.PublicEndpoint), "/")
		pub, err := url.Parse(cfg.PublicEndpoint)
		if err != nil || pub.Scheme == "" || pub.Host == "" {
			return nil, fmt.Errorf("invalid s3 publicEndpoint %q", cfg.PublicEndpoint)
		}
		publicBase = pub
	}

	threshold := cfg.MultipartThreshold
	if threshold <= 0 {
		threshold = defaultMultipartThreshold
	}
	partSize := cfg.PartSize
	if partSize <= 0 {
		partSize = defaultPartSize
	}

	concurrency := cfg.MultipartConcurrency
	if concurrency == 0 {
		concurrency = 4
	}
	if concurrency < 1 || concurrency > cap(globalPartSlots) {
		return nil, fmt.Errorf("multipartConcurrency must be between 1 and %d", cap(globalPartSlots))
	}
	transport := &http.Transport{
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     90 * time.Second,
	}
	credentials, err := loadSigningCredentials(ctx, cfg)
	if err != nil {
		return nil, err
	}
	store := &Store{
		credentials:        credentials,
		cfg:                cfg,
		baseURL:            parsed,
		publicBaseURL:      publicBase,
		multipartThreshold: threshold,
		partSize:           partSize,
		partSlots:          make(chan struct{}, concurrency),
	}
	store.client = &http.Client{Transport: signedTransport{store, transport}, Timeout: 10 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return store, nil
}

func (s *Store) Driver() string { return "s3" }

func (s *Store) bucketURL() *url.URL {
	u := *s.baseURL
	if s.cfg.PathStyle {
		u.Path = strings.TrimRight(u.Path, "/") + "/" + s.cfg.Bucket
	} else {
		u.Host = s.cfg.Bucket + "." + u.Host
		if u.Path == "" {
			u.Path = "/"
		}
	}
	return &u
}

func (s *Store) objectURL(key string) *url.URL {
	return s.objectURLWithBase(s.baseURL, key)
}

func (s *Store) objectURLWithBase(base *url.URL, key string) *url.URL {
	u := *base
	cleanKey := strings.TrimLeft(key, "/")
	if s.cfg.PathStyle {
		u.Path = strings.TrimRight(u.Path, "/") + "/" + s.cfg.Bucket + "/" + cleanKey
	} else {
		u.Host = s.cfg.Bucket + "." + u.Host
		u.Path = strings.TrimRight(u.Path, "/") + "/" + cleanKey
	}
	return &u
}

func blobKey(sha256Hex string) string {
	return fmt.Sprintf("blobs/%s/%s/%s", sha256Hex[:2], sha256Hex[2:4], sha256Hex)
}

// EnsureBucket verifies the bucket exists and creates it on 404 (idempotent for RustFS / MinIO / S3).
func (s *Store) EnsureBucket(ctx context.Context) error {
	headReq, err := http.NewRequestWithContext(ctx, http.MethodHead, s.bucketURL().String(), nil)
	if err != nil {
		return err
	}
	s.signV4(headReq, emptySHA256)
	resp, err := s.client.Do(headReq)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("s3 head bucket failed (%d)", resp.StatusCode)
	}

	putReq, err := http.NewRequestWithContext(ctx, http.MethodPut, s.bucketURL().String(), nil)
	if err != nil {
		return err
	}
	s.signV4(putReq, emptySHA256)
	putResp, err := s.client.Do(putReq)
	if err != nil {
		return err
	}
	defer putResp.Body.Close()
	if putResp.StatusCode >= 300 && putResp.StatusCode != http.StatusConflict {
		body, _ := io.ReadAll(io.LimitReader(putResp.Body, 1024))
		return fmt.Errorf("s3 create bucket failed (%d): %s", putResp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (s *Store) Put(ctx context.Context, r io.Reader) (spi.BlobDigest, error) {
	return s.PutWithKey(ctx, r, nil)
}

func (s *Store) PutWithKey(ctx context.Context, r io.Reader, prepare func(spi.BlobDigest) (string, error)) (spi.BlobDigest, error) {
	// Spool to temp file to compute all digests + exact Content-Length without buffering large artifacts in RAM.
	tmp, err := os.CreateTemp("", "arka-s3-*")
	if err != nil {
		return spi.BlobDigest{}, err
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()

	h256 := sha256.New()
	h512 := sha512.New()
	h1 := sha1.New()
	hmd5 := md5.New()
	parts, n, err := spoolParts(ctx, io.MultiWriter(tmp, h256, h512, h1, hmd5), r, s.partSize, s.multipartThreshold)
	if err != nil {
		return spi.BlobDigest{}, err
	}

	digest := spi.BlobDigest{
		SHA256:    hex.EncodeToString(h256.Sum(nil)),
		SHA512:    hex.EncodeToString(h512.Sum(nil)),
		SHA1:      hex.EncodeToString(h1.Sum(nil)),
		MD5:       hex.EncodeToString(hmd5.Sum(nil)),
		SizeBytes: n,
	}

	objectKey := digest.SHA256
	if prepare != nil {
		objectKey, err = prepare(digest)
		if err != nil || objectKey == "" {
			return digest, err
		}
	}
	// Content-addressed dedup: skip redundant upload when identical blob is already stored.
	if !spi.ValidBlobKey(objectKey) {
		return spi.BlobDigest{}, fmt.Errorf("invalid blob key")
	}
	if prepare == nil {
		if exists, err := s.Exists(ctx, objectKey); err == nil && exists {
			return digest, nil
		}
	}

	key := blobKey(objectKey)
	if n >= s.multipartThreshold {
		if err := s.putMultipart(ctx, key, tmp, parts); err != nil {
			return spi.BlobDigest{}, err
		}
		return digest, nil
	}

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return spi.BlobDigest{}, err
	}
	var body io.Reader = tmp
	if n == 0 {
		// A non-nil body with ContentLength 0 otherwise uses chunked framing.
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.objectURL(key).String(), body)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	req.ContentLength = n
	s.signV4(req, digest.SHA256)

	resp, err := s.client.Do(req)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return spi.BlobDigest{}, fmt.Errorf("s3 put failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return digest, nil
}

func (s *Store) Open(ctx context.Context, sha256Hex string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.objectURL(blobKey(sha256Hex)).String(), nil)
	if err != nil {
		return nil, err
	}
	s.signV4(req, emptySHA256)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, os.ErrNotExist
	}
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("s3 get failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp.Body, nil
}

// OpenRange fetches an inclusive byte slice [start, end] directly via HTTP Range from RustFS / S3.
func (s *Store) OpenRange(ctx context.Context, sha256Hex string, start, end int64) (io.ReadCloser, error) {
	if start < 0 || end < start {
		return nil, fmt.Errorf("invalid byte range %d-%d", start, end)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.objectURL(blobKey(sha256Hex)).String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	s.signV4(req, emptySHA256)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, os.ErrNotExist
	}
	if resp.StatusCode == http.StatusPartialContent {
		return resp.Body, nil
	}
	if resp.StatusCode == http.StatusOK {
		// Defensive fallback if an S3-compatible proxy ignores Range and returns 200.
		if start > 0 {
			if _, err := io.CopyN(io.Discard, resp.Body, start); err != nil {
				_ = resp.Body.Close()
				return nil, err
			}
		}
		return &rangeBodyWrapper{
			Reader: io.LimitReader(resp.Body, end-start+1),
			Closer: resp.Body,
		}, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	_ = resp.Body.Close()
	return nil, fmt.Errorf("s3 range get failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
}

type rangeBodyWrapper struct {
	io.Reader
	io.Closer
}

func (s *Store) Exists(ctx context.Context, sha256Hex string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, s.objectURL(blobKey(sha256Hex)).String(), nil)
	if err != nil {
		return false, err
	}
	s.signV4(req, emptySHA256)
	resp, err := s.client.Do(req)
	if err != nil {
		return false, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode >= 300 {
		return false, fmt.Errorf("s3 head object failed (%d)", resp.StatusCode)
	}
	return true, nil
}

func (s *Store) Delete(ctx context.Context, sha256Hex string) error {
	if spi.BlobDeletionIdentity(ctx) != "" {
		if err := spi.CheckBlobDeletionIdentity(ctx, s.backendIdentity()); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.objectURL(blobKey(sha256Hex)).String(), nil)
	if err != nil {
		return err
	}
	s.signV4(req, emptySHA256)
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("s3 delete failed (%d)", resp.StatusCode)
	}
	return nil
}

func (s *Store) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, s.bucketURL().String(), nil)
	if err != nil {
		return err
	}
	s.signV4(req, emptySHA256)
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("s3 bucket health failed (%d)", resp.StatusCode)
	}
	return nil
}

// PresignGet generates a SigV4 presigned GET URL valid for ttl so clients can download
// directly from RustFS / S3 without proxying bytes through Arka. When PublicEndpoint is
// configured, the URL is signed against that external host for split internal/external networks.
func (s *Store) PresignGet(ctx context.Context, sha256Hex string, ttl time.Duration) (string, error) {
	if len(sha256Hex) < 4 {
		return "", fmt.Errorf("invalid sha256 digest %q", sha256Hex)
	}
	base := s.publicBaseURL
	if base == nil {
		base = s.baseURL
	}
	creds, err := s.credentials.snapshot(ctx)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	if ttl <= 0 {
		ttl = time.Minute
	}
	if creds.CanExpire {
		ttl = min(ttl, creds.Expires.Sub(now)-credentialMargin)
	} else if creds.SessionToken != "" {
		return "", fmt.Errorf("cannot presign with unknown session credential expiration")
	}
	if ttl < time.Second {
		return "", fmt.Errorf("presign lifetime is less than one second")
	}
	return s.presignV4At(http.MethodGet, s.objectURLWithBase(base, blobKey(sha256Hex)), ttl, now, creds), nil
}
