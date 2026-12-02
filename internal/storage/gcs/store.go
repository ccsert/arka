package gcs

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
)

type Store struct {
	endpoint       *url.URL
	bucket, prefix string
	client         *http.Client
	tokens         *tokenCache
}

type objectMetadata struct {
	Name    string    `json:"name"`
	Size    *int64    `json:"size,string"`
	Updated time.Time `json:"updated"`
}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

func (*Store) Driver() string { return "gcs" }

func (s *Store) withPrefix(name string) string {
	if s.prefix == "" {
		return name
	}
	return s.prefix + "/" + name
}

func (s *Store) name(key string) (string, error) {
	if !spi.ValidBlobKey(key) {
		return "", errors.New("invalid GCS blob key")
	}
	return s.withPrefix("blobs/" + key[:2] + "/" + key[2:4] + "/" + key), nil
}

func (s *Store) objectsURL() *url.URL {
	return s.endpoint.JoinPath("storage", "v1", "b", s.bucket, "o")
}

func (s *Store) objectURL(name string) *url.URL {
	u := s.objectsURL()
	u.RawPath = u.EscapedPath() + "/" + url.PathEscape(name)
	u.Path += "/" + name
	return u
}

type objectStatusError struct {
	action   string
	code     int
	notFound bool
}

func (e objectStatusError) Error() string {
	return fmt.Sprintf("GCS %s failed (HTTP %d)", e.action, e.code)
}

func hasStatus(err error, code int) bool {
	var response objectStatusError
	return errors.As(err, &response) && response.code == code
}

func confirmedNotFound(err error) bool {
	var response objectStatusError
	return errors.As(err, &response) && response.notFound
}

func readObjectError(action string, resp *http.Response) error {
	defer resp.Body.Close()
	result := objectStatusError{action: action, code: resp.StatusCode}
	if resp.StatusCode != http.StatusNotFound {
		return result
	}
	const maxErrorBody = 16 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
	var envelope struct {
		Error struct {
			Code   int `json:"code"`
			Errors []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	if err != nil || len(body) > maxErrorBody || json.Unmarshal(body, &envelope) != nil ||
		envelope.Error.Code != http.StatusNotFound || len(envelope.Error.Errors) == 0 {
		return result
	}
	for _, entry := range envelope.Error.Errors {
		if entry.Reason != "notFound" {
			return result
		}
	}
	result.notFound = true
	return result
}

func transportError(ctx context.Context, action string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fmt.Errorf("GCS %s failed", action)
}

func (s *Store) request(ctx context.Context, action, method string, u *url.URL, headers http.Header, body io.Reader, size int64, wantStatus int) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, transportError(ctx, action)
	}
	if headers != nil {
		req.Header = headers
	}
	if body != nil {
		req.ContentLength = size
	}
	if s.tokens != nil {
		token, err := s.tokens.get(ctx)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, transportError(ctx, action)
	}
	if resp.StatusCode != wantStatus {
		return nil, readObjectError(action, resp)
	}
	return resp, nil
}

func closeResponse(resp *http.Response) {
	// Drain bounded metadata responses to allow connection reuse.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
	_ = resp.Body.Close()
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

func (s *Store) Put(ctx context.Context, r io.Reader) (spi.BlobDigest, error) {
	return s.PutWithKey(ctx, r, nil)
}

func (s *Store) PutWithKey(ctx context.Context, r io.Reader, prepare func(spi.BlobDigest) (string, error)) (spi.BlobDigest, error) {
	f, err := os.CreateTemp("", "arka-gcs-blob-*")
	if err != nil {
		return spi.BlobDigest{}, err
	}
	defer os.Remove(f.Name())
	defer f.Close()

	h256, h512, h1, hmd5, crc := sha256.New(), sha512.New(), sha1.New(), md5.New(), crc32.New(castagnoli)
	n, err := io.Copy(io.MultiWriter(f, h256, h512, h1, hmd5, crc), contextReader{ctx, r})
	if err != nil {
		return spi.BlobDigest{}, err
	}
	digest := spi.BlobDigest{SHA256: hex.EncodeToString(h256.Sum(nil)), SHA512: hex.EncodeToString(h512.Sum(nil)),
		SHA1: hex.EncodeToString(h1.Sum(nil)), MD5: hex.EncodeToString(hmd5.Sum(nil)), SizeBytes: n}
	key := digest.SHA256
	if prepare != nil {
		key, err = prepare(digest)
		if err != nil || key == "" {
			return digest, err
		}
	}
	name, err := s.name(key)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	err = s.insert(ctx, name, io.NewSectionReader(f, 0, n), n, crc.Sum32())
	if err != nil && !hasStatus(err, http.StatusPreconditionFailed) {
		return spi.BlobDigest{}, err
	}
	return digest, nil
}

// insert streams a JSON API multipart/related upload with a CRC32C the
// server checks before publishing. The precondition gives all objects
// immutable content, including parts shared by multiple Arka replicas.
func (s *Store) insert(ctx context.Context, name string, data io.Reader, size int64, crc uint32) error {
	var framing bytes.Buffer
	writer := multipart.NewWriter(&framing)
	meta, err := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}})
	if err != nil {
		return err
	}
	var checksum [4]byte
	binary.BigEndian.PutUint32(checksum[:], crc)
	err = json.NewEncoder(meta).Encode(struct {
		Name   string `json:"name"`
		CRC32C string `json:"crc32c"`
	}{name, base64.StdEncoding.EncodeToString(checksum[:])})
	if err != nil {
		return err
	}
	if _, err := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/octet-stream"}}); err != nil {
		return err
	}
	split := framing.Len()
	if err := writer.Close(); err != nil {
		return err
	}
	frame := framing.Bytes()
	body := io.MultiReader(bytes.NewReader(frame[:split]), data, bytes.NewReader(frame[split:]))
	u := s.endpoint.JoinPath("upload", "storage", "v1", "b", s.bucket, "o")
	u.RawQuery = url.Values{"uploadType": {"multipart"}, "ifGenerationMatch": {"0"}}.Encode()
	headers := http.Header{"Content-Type": {"multipart/related; boundary=" + writer.Boundary()}}
	resp, err := s.request(ctx, "upload object", http.MethodPost, u, headers, body, size+int64(len(frame)), http.StatusOK)
	if err != nil {
		return err
	}
	closeResponse(resp)
	return nil
}

func (s *Store) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	name, err := s.name(key)
	if err != nil {
		return nil, err
	}
	return s.open(ctx, name, "")
}

func (s *Store) OpenRange(ctx context.Context, key string, start, end int64) (io.ReadCloser, error) {
	if start < 0 || end < start || end == math.MaxInt64 {
		return nil, errors.New("invalid GCS byte range")
	}
	name, err := s.name(key)
	if err != nil {
		return nil, err
	}
	return s.open(ctx, name, strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10))
}

func (s *Store) open(ctx context.Context, name, span string) (io.ReadCloser, error) {
	u := s.objectURL(name)
	u.RawQuery = "alt=media"
	headers := http.Header{"Accept-Encoding": {"identity"}}
	want := http.StatusOK
	if span != "" {
		headers.Set("Range", "bytes="+span)
		want = http.StatusPartialContent
	}
	resp, err := s.request(ctx, "download object", http.MethodGet, u, headers, nil, 0, want)
	if err != nil {
		return nil, err
	}
	if span != "" && !strings.HasPrefix(resp.Header.Get("Content-Range"), "bytes "+span+"/") {
		_ = resp.Body.Close()
		return nil, errors.New("unexpected GCS content range")
	}
	return resp.Body, nil
}

func (s *Store) Exists(ctx context.Context, key string) (bool, error) {
	name, err := s.name(key)
	if err != nil {
		return false, err
	}
	u := s.objectURL(name)
	u.RawQuery = "fields=name"
	resp, err := s.request(ctx, "stat object", http.MethodGet, u, nil, nil, 0, http.StatusOK)
	if confirmedNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	closeResponse(resp)
	return true, nil
}

func (s *Store) Delete(ctx context.Context, key string) error {
	name, err := s.name(key)
	if err != nil {
		return err
	}
	if err := spi.CheckBlobDeletionIdentity(ctx, backendIdentity(s.endpoint, s.bucket, s.prefix)); err != nil {
		return err
	}
	return s.delete(ctx, name)
}

func (s *Store) delete(ctx context.Context, name string) error {
	resp, err := s.request(ctx, "delete object", http.MethodDelete, s.objectURL(name), nil, nil, 0, http.StatusNoContent)
	if confirmedNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	closeResponse(resp)
	return nil
}

func (s *Store) Health(ctx context.Context) (err error) {
	name := s.withPrefix(".arka-health/" + uuid.NewString())
	probe := []byte("GCS health probe")
	err = s.insert(ctx, name, bytes.NewReader(probe), int64(len(probe)), crc32.Checksum(probe, castagnoli))
	if err != nil && hasStatus(err, http.StatusPreconditionFailed) {
		return err
	}
	// An upload can commit even if the client loses its response.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		err = errors.Join(err, s.delete(cleanup, name))
	}()
	if err != nil {
		return err
	}
	body, err := s.open(ctx, name, "")
	if err != nil {
		return err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, int64(len(probe)+1)))
	if err != nil || !bytes.Equal(data, probe) {
		return errors.New("failed to read GCS health probe")
	}
	return nil
}

var (
	_ spi.KeyedBlobStore = (*Store)(nil)
	_ spi.RangeBlobStore = (*Store)(nil)
)
