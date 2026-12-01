// Package azure implements content-addressed storage on Azure block blobs.
package azure

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/streaming"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blockblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
)

type Config struct {
	AccountName string `json:"accountName"`
	Container   string `json:"container"`
	Endpoint    string `json:"endpoint"`
	Prefix      string `json:"prefix"`
	AuthMode    string `json:"authMode"`
	AccountKey  string `json:"accountKey"`
	SASToken    string `json:"sasToken"`
}

type Store struct {
	container *container.Client
	prefix    string
}

type sharedKeyStore struct{ *Store }

var (
	accountName   = regexp.MustCompile(`^[a-z0-9]{3,24}$`)
	containerName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

	prefixSegment = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)
)

func Factory(_ context.Context, raw json.RawMessage) (spi.BlobStore, error) {
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, domain.InvalidInput("invalid Azure Blob configuration")
	}
	store, err := New(cfg)
	if err != nil {
		return nil, domain.InvalidInput(err.Error())
	}
	return store, nil
}

func storageLocation(cfg Config) (*url.URL, string, error) {
	if !accountName.MatchString(cfg.AccountName) || !containerName.MatchString(cfg.Container) ||
		strings.Contains(cfg.Container, "--") {
		return nil, "", errors.New("invalid Azure Blob accountName or container")
	}
	prefix := strings.TrimSuffix(cfg.Prefix, "/")
	if prefix != "" {
		for segment := range strings.SplitSeq(prefix, "/") {
			if !prefixSegment.MatchString(segment) {
				return nil, "", errors.New("invalid Azure Blob prefix")
			}
		}
	}
	if len(prefix) > 900 {
		return nil, "", errors.New("Azure Blob prefix is too long")
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = "https://" + cfg.AccountName + ".blob.core.windows.net"
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, "", errors.New("invalid Azure Blob endpoint")
	}
	ip := net.ParseIP(u.Hostname())
	local := u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
	if u.Scheme != "https" && !(local && u.Scheme == "http" && cfg.AuthMode != "default_credential") {
		return nil, "", errors.New("Azure Blob endpoint requires HTTPS outside a loopback emulator")
	}
	return u.JoinPath(cfg.Container), prefix, nil
}

func BackendIdentity(raw json.RawMessage) string {
	var cfg Config
	if json.Unmarshal(raw, &cfg) != nil {
		return ""
	}
	u, prefix, err := storageLocation(cfg)
	if err != nil {
		return ""
	}
	return containerBackendIdentity(u, prefix)
}

func containerBackendIdentity(u *url.URL, prefix string) string {
	if endpoint := spi.BlobEndpointIdentity(u); endpoint != "" {
		return spi.BlobBackendIdentity("azure_blob", endpoint, prefix)
	}
	return ""
}

func New(cfg Config) (spi.BlobStore, error) {
	u, prefix, err := storageLocation(cfg)
	if err != nil {
		return nil, err
	}
	// Do not forward storage credentials on redirects. SDK errors may contain SAS URLs.
	opts := &container.ClientOptions{ClientOptions: policy.ClientOptions{Transport: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}}
	s := &Store{prefix: prefix}
	switch cfg.AuthMode {
	case "shared_key":
		if cfg.AccountKey == "" || cfg.SASToken != "" {
			return nil, errors.New("shared_key requires only accountKey")
		}
		credential, err := azblob.NewSharedKeyCredential(cfg.AccountName, cfg.AccountKey)
		if err != nil {
			return nil, errors.New("invalid Azure Blob accountKey")
		}
		s.container, err = container.NewClientWithSharedKeyCredential(u.String(), credential, opts)
		if err != nil {
			return nil, errors.New("initialize Azure Blob shared key client")
		}
		return &sharedKeyStore{s}, nil
	case "sas":
		q, err := url.ParseQuery(strings.TrimPrefix(cfg.SASToken, "?"))
		if err != nil || len(q["sig"]) != 1 || q.Get("sig") == "" || cfg.AccountKey != "" {
			return nil, errors.New("sas requires only a valid sasToken")
		}
		u.RawQuery = q.Encode()
		s.container, err = container.NewClientWithNoCredential(u.String(), opts)
		if err != nil {
			return nil, errors.New("initialize Azure Blob SAS client")
		}
	case "default_credential":
		if cfg.AccountKey != "" || cfg.SASToken != "" {
			return nil, errors.New("default_credential cannot include stored Azure credentials")
		}
		credential, err := azidentity.NewDefaultAzureCredential(nil)
		if err != nil {
			return nil, errors.New("initialize Azure default credential chain")
		}
		s.container, err = container.NewClient(u.String(), credential, opts)
		if err != nil {
			return nil, errors.New("initialize Azure Blob default credential client")
		}
	default:
		return nil, errors.New("unsupported Azure Blob authMode")
	}
	return s, nil
}

func (*Store) Driver() string { return "azure_blob" }

func (s *Store) name(digest string) (string, error) {
	if !spi.ValidBlobKey(digest) {
		return "", errors.New("invalid Azure Blob SHA-256 digest")
	}
	return s.withPrefix("blobs/" + digest[:2] + "/" + digest[2:4] + "/" + digest), nil
}

func (s *Store) withPrefix(name string) string {
	if s.prefix == "" {
		return name
	}
	return s.prefix + "/" + name
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func (s *Store) Put(ctx context.Context, body io.Reader) (spi.BlobDigest, error) {
	return s.PutWithKey(ctx, body, nil)
}

func (s *Store) PutWithKey(ctx context.Context, body io.Reader, prepare func(spi.BlobDigest) (string, error)) (spi.BlobDigest, error) {
	f, err := os.CreateTemp("", "arka-azure-blob-*")
	if err != nil {
		return spi.BlobDigest{}, err
	}
	defer os.Remove(f.Name())
	defer f.Close()

	h256, h512, h1, hmd5 := sha256.New(), sha512.New(), sha1.New(), md5.New()
	n, err := io.Copy(io.MultiWriter(f, h256, h512, h1, hmd5), contextReader{ctx, body})
	if err != nil {
		return spi.BlobDigest{}, err
	}
	digest := spi.BlobDigest{SHA256: hex.EncodeToString(h256.Sum(nil)), SHA512: hex.EncodeToString(h512.Sum(nil)),
		SHA1: hex.EncodeToString(h1.Sum(nil)), MD5: hex.EncodeToString(hmd5.Sum(nil)), SizeBytes: n}
	objectKey := digest.SHA256
	if prepare != nil {
		objectKey, err = prepare(digest)
		if err != nil || objectKey == "" {
			return digest, err
		}
	}
	key, err := s.name(objectKey)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	object := s.container.NewBlockBlobClient(key)
	err = upload(ctx, object, f, n)
	if err != nil && !statusIs(err, http.StatusPreconditionFailed, http.StatusConflict, "BlobAlreadyExists") {
		// Another writer can commit the same digest while this upload is staging blocks.
		if statusIs(err, http.StatusBadRequest, 0, "") {
			if exists, checkErr := s.Exists(ctx, objectKey); checkErr == nil && exists {
				return digest, nil
			}
		}
		return spi.BlobDigest{}, backendError("upload blob", err)
	}
	return digest, nil
}

func upload(ctx context.Context, object *blockblob.Client, f *os.File, n int64) error {
	const blockSize int64 = 8 << 20
	condition := &blob.AccessConditions{ModifiedAccessConditions: &blob.ModifiedAccessConditions{IfNoneMatch: new(azcore.ETagAny)}}
	if n <= blockSize {
		_, err := object.UploadFile(ctx, f, &blockblob.UploadFileOptions{AccessConditions: condition})
		return err
	}
	if n > blockSize*blockblob.MaxBlocks {
		return errors.New("Azure Blob upload exceeds block limit")
	}
	id := uuid.NewString()
	blocks := make([]string, 0, (n+blockSize-1)/blockSize)
	for offset := int64(0); offset < n; offset += blockSize {
		name := base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "%s:%05d", id, len(blocks)))
		section := io.NewSectionReader(f, offset, min(blockSize, n-offset))
		if _, err := object.StageBlock(ctx, name, streaming.NopCloser(section), nil); err != nil {
			return err
		}
		blocks = append(blocks, name)
	}
	_, err := object.CommitBlockList(ctx, blocks, &blockblob.CommitBlockListOptions{AccessConditions: condition})
	return err
}

func (s *Store) Open(ctx context.Context, digest string) (io.ReadCloser, error) {
	return s.open(ctx, digest, blob.HTTPRange{})
}

func (s *Store) OpenRange(ctx context.Context, digest string, start, end int64) (io.ReadCloser, error) {
	if start < 0 || end < start || end == math.MaxInt64 {
		return nil, errors.New("invalid Azure Blob byte range")
	}
	return s.open(ctx, digest, blob.HTTPRange{Offset: start, Count: end - start + 1})
}

func (s *Store) open(ctx context.Context, digest string, span blob.HTTPRange) (io.ReadCloser, error) {
	key, err := s.name(digest)
	if err != nil {
		return nil, err
	}
	response, err := s.container.NewBlobClient(key).DownloadStream(ctx, &blob.DownloadStreamOptions{Range: span})
	if err != nil {
		return nil, backendError("download blob", err)
	}
	return response.NewRetryReader(ctx, nil), nil
}

func (s *Store) Exists(ctx context.Context, digest string) (bool, error) {
	key, err := s.name(digest)
	if err != nil {
		return false, err
	}
	_, err = s.container.NewBlobClient(key).GetProperties(ctx, nil)
	if statusIs(err, http.StatusNotFound, 0, "") {
		return false, nil
	}
	return err == nil, backendError("get blob properties", err)
}

func (s *Store) Delete(ctx context.Context, digest string) error {
	if spi.BlobDeletionIdentity(ctx) != "" {
		u, _ := url.Parse(s.container.URL())
		if err := spi.CheckBlobDeletionIdentity(ctx, containerBackendIdentity(u, s.prefix)); err != nil {
			return err
		}
	}
	key, err := s.name(digest)
	if err != nil {
		return err
	}
	_, err = s.container.NewBlobClient(key).Delete(ctx, nil)
	if statusIs(err, http.StatusNotFound, 0, "") {
		return nil
	}
	return backendError("delete blob", err)
}

func (s *Store) Health(ctx context.Context) error {
	key := s.withPrefix(".arka-health/" + uuid.NewString())
	probe := s.container.NewBlockBlobClient(key)
	_, err := probe.UploadBuffer(ctx, nil, nil)
	if err != nil {
		return backendError("write health probe", err)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_, err = probe.Delete(cleanup, nil)
	return backendError("delete health probe", err)
}

func (s *sharedKeyStore) PresignGet(ctx context.Context, digest string, ttl time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if ttl <= 0 || ttl > 7*24*time.Hour {
		return "", errors.New("invalid Azure Blob download TTL")
	}
	key, err := s.name(digest)
	if err != nil {
		return "", err
	}
	u, err := s.container.NewBlobClient(key).GetSASURL(sas.BlobPermissions{Read: true}, time.Now().UTC().Add(ttl), nil)
	if err != nil {
		return "", backendError("sign blob download", err)
	}
	return u, nil
}

func statusIs(err error, status, alternate int, alternateCode string) bool {
	var response *azcore.ResponseError
	return errors.As(err, &response) &&
		(response.StatusCode == status || response.StatusCode == alternate && response.ErrorCode == alternateCode)
}

func backendError(action string, err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var response *azcore.ResponseError
	if errors.As(err, &response) {
		return fmt.Errorf("Azure Blob %s failed (HTTP %d)", action, response.StatusCode)
	}
	return fmt.Errorf("Azure Blob %s failed", action)
}

var (
	_ spi.BlobStore            = (*Store)(nil)
	_ spi.RangeBlobStore       = (*Store)(nil)
	_ spi.PresignableBlobStore = (*sharedKeyStore)(nil)
)
