package s3

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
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

// Config configures an S3-compatible BlobStore (AWS S3, RustFS, MinIO, Ceph RGW).
type Config struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	AccessKey string `json:"accessKey"`
	SecretKey string `json:"secretKey"`
	PathStyle bool   `json:"pathStyle"`
}

// Store implements spi.BlobStore against any S3-compatible API using zero-dependency SigV4 signing.
type Store struct {
	cfg    Config
	client *http.Client
}

func Factory(_ context.Context, raw json.RawMessage) (spi.BlobStore, error) {
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("invalid s3 storage config: %w", err)
	}
	return New(cfg)
}

func New(cfg Config) (*Store, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("s3 config requires endpoint, bucket, accessKey, and secretKey")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	cfg.Endpoint = strings.TrimRight(cfg.Endpoint, "/")
	return &Store{
		cfg:    cfg,
		client: &http.Client{Timeout: 5 * time.Minute},
	}, nil
}

func (s *Store) Driver() string { return "s3" }

func (s *Store) objectURL(key string) string {
	return fmt.Sprintf("%s/%s/%s", s.cfg.Endpoint, url.PathEscape(s.cfg.Bucket), strings.TrimLeft(key, "/"))
}

func blobKey(sha256Hex string) string {
	return fmt.Sprintf("blobs/%s/%s/%s", sha256Hex[:2], sha256Hex[2:4], sha256Hex)
}

func (s *Store) Put(ctx context.Context, r io.Reader) (spi.BlobDigest, error) {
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
	h1 := sha1.New()
	hmd5 := md5.New()
	n, err := io.Copy(io.MultiWriter(tmp, h256, h1, hmd5), r)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return spi.BlobDigest{}, err
	}

	digest := spi.BlobDigest{
		SHA256:    hex.EncodeToString(h256.Sum(nil)),
		SHA1:      hex.EncodeToString(h1.Sum(nil)),
		MD5:       hex.EncodeToString(hmd5.Sum(nil)),
		SizeBytes: n,
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.objectURL(blobKey(digest.SHA256)), tmp)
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.objectURL(blobKey(sha256Hex)), nil)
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

func (s *Store) Exists(ctx context.Context, sha256Hex string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, s.objectURL(blobKey(sha256Hex)), nil)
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
	return resp.StatusCode < 300, nil
}

func (s *Store) Delete(ctx context.Context, sha256Hex string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.objectURL(blobKey(sha256Hex)), nil)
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
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, fmt.Sprintf("%s/%s", s.cfg.Endpoint, url.PathEscape(s.cfg.Bucket)), nil)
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

const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func (s *Store) signV4(req *http.Request, payloadHash string) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Header.Set("Host", req.URL.Host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", req.URL.Host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		req.URL.RawQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	sum := sha256.Sum256([]byte(canonicalRequest))
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.cfg.Region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(sum[:]),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+s.cfg.SecretKey), dateStamp)
	kRegion := hmacSHA256(kDate, s.cfg.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.cfg.AccessKey, scope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)
	_ = bytes.Buffer{}
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}
