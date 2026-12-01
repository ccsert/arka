package fs

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Config configures the local content-addressed filesystem BlobStore.
type Config struct {
	RootDir        string `json:"rootDir"`
	FSAccelEnabled bool   `json:"fsAccelEnabled"`
	FSAccelPrefix  string `json:"fsAccelPrefix"`
	FSAccelHeader  string `json:"fsAccelHeader"`
}

// Store implements spi.BlobStore on local POSIX filesystems using atomic temp+rename writes.
type Store struct {
	root                           string
	redirectHeader, redirectPrefix string
}

func Factory(_ context.Context, raw json.RawMessage) (spi.BlobStore, error) {
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("invalid fs storage config: %w", err)
	}
	if cfg.FSAccelEnabled {
		if err := cfg.validateRedirect(); err != nil {
			return nil, domain.InvalidInput(err.Error())
		}
	}
	s, err := New(cfg.RootDir)
	if err != nil {
		return nil, err
	}
	if cfg.FSAccelEnabled {
		s.redirectHeader, s.redirectPrefix = cfg.FSAccelHeader, cfg.FSAccelPrefix
	}
	return s, nil
}

func New(rootDir string) (*Store, error) {
	if rootDir == "" {
		return nil, fmt.Errorf("fs blob store rootDir is required")
	}
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(abs, ".tmp"), 0o755); err != nil {
		return nil, fmt.Errorf("create fs blob root: %w", err)
	}
	return &Store{root: abs}, nil
}

func (s *Store) Driver() string { return "fs" }

func (s *Store) blobPath(sha256Hex string) (string, error) {
	if !spi.ValidBlobKey(sha256Hex) {
		return "", fmt.Errorf("invalid sha256 digest %q", sha256Hex)
	}
	return filepath.Join(s.root, sha256Hex[:2], sha256Hex[2:4], sha256Hex), nil
}

func (s *Store) Put(ctx context.Context, r io.Reader) (spi.BlobDigest, error) {
	return s.PutWithKey(ctx, r, nil)
}

func (s *Store) PutWithKey(ctx context.Context, r io.Reader, prepare func(spi.BlobDigest) (string, error)) (spi.BlobDigest, error) {
	if err := ctx.Err(); err != nil {
		return spi.BlobDigest{}, err
	}
	tmp, err := os.CreateTemp(filepath.Join(s.root, ".tmp"), "blob-*")
	if err != nil {
		return spi.BlobDigest{}, fmt.Errorf("create temp blob: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	h256 := sha256.New()
	h512 := sha512.New()
	h1 := sha1.New()
	hmd5 := md5.New()
	mw := io.MultiWriter(tmp, h256, h512, h1, hmd5)

	n, err := io.Copy(mw, r)
	if err != nil {
		return spi.BlobDigest{}, fmt.Errorf("stream blob bytes: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return spi.BlobDigest{}, fmt.Errorf("fsync temp blob: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return spi.BlobDigest{}, fmt.Errorf("close temp blob: %w", err)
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
	dst, err := s.blobPath(objectKey)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return spi.BlobDigest{}, fmt.Errorf("create blob shard dir: %w", err)
	}
	if _, statErr := os.Stat(dst); statErr == nil {
		// Content-addressed duplicate already exists; discard temp file cleanly.
		_ = os.Remove(tmpPath)
		cleanup = false
		return digest, nil
	}
	if err := ctx.Err(); err != nil {
		return spi.BlobDigest{}, err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return spi.BlobDigest{}, fmt.Errorf("commit blob rename: %w", err)
	}
	cleanup = false
	return digest, nil
}

func (s *Store) Open(ctx context.Context, sha256Hex string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := s.blobPath(sha256Hex)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

// OpenRange opens an inclusive byte slice [start, end] using OS seek without reading skipped bytes.
func (s *Store) OpenRange(ctx context.Context, sha256Hex string, start, end int64) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if start < 0 || end < start {
		return nil, fmt.Errorf("invalid byte range %d-%d", start, end)
	}
	p, err := s.blobPath(sha256Hex)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &limitedReadCloser{
		Reader: io.LimitReader(f, end-start+1),
		Closer: f,
	}, nil
}

type limitedReadCloser struct {
	io.Reader
	io.Closer
}

var (
	_ spi.BlobStore      = (*Store)(nil)
	_ spi.RangeBlobStore = (*Store)(nil)
)

func (s *Store) Exists(ctx context.Context, sha256Hex string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	p, err := s.blobPath(sha256Hex)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(p)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (s *Store) Delete(ctx context.Context, sha256Hex string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := s.blobPath(sha256Hex)
	if err != nil {
		return err
	}
	if spi.BlobDeletionIdentity(ctx) == "" {
		err = os.Remove(p)
	} else {
		// Pin the directory across verification and unlink. If its configured
		// path is retargeted during removal, this handle cannot follow it.
		root, err := os.OpenRoot(s.root)
		if err != nil {
			return spi.CheckBlobDeletionIdentity(ctx, "")
		}
		defer root.Close()
		info, err := root.Stat(".")
		if err != nil {
			return spi.CheckBlobDeletionIdentity(ctx, "")
		}
		if err := spi.CheckBlobDeletionIdentity(ctx, directoryIdentity(info)); err != nil {
			return err
		}
		return removeFromRoot(root, sha256Hex)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func removeFromRoot(root *os.Root, key string) error {
	err := root.Remove(filepath.Join(key[:2], key[2:4], key))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Store) Health(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(s.root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", s.root)
	}
	return nil
}
