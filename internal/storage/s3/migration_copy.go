package s3

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	awsv4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (s *Store) MigrationCopyIdentity() string {
	return s.cfg.Endpoint + "/" + s.cfg.Bucket
}

var migrationCopyBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
var migrationCopyETag = regexp.MustCompile(`^"[A-Za-z0-9-]{1,128}"$`)

// CopyVerifiedMigrationBlob copies a trusted, conditionally selected source
// object into an unpublished destination generation, then verifies its bytes.
// The caller must manage the generation lease and publication; this method
// cannot decide which source object a migration is authorized to access.
func (s *Store) CopyVerifiedMigrationBlob(ctx context.Context, source spi.MigrationObjectCopy, generation string) (spi.BlobDigest, error) {
	const maxSingleCopy = 5_000_000_000
	if !spi.IsGenerationKey(generation) || !spi.ValidBlobKey(generation) || !migrationCopyBucket.MatchString(source.Bucket) ||
		source.Key == "" || source.Size < 0 || source.Size > maxSingleCopy || len(source.SHA256) != 64 ||
		!strings.HasPrefix(generation, source.SHA256) || ((source.VersionID == "" || source.VersionID == "null") && source.ETag == "") ||
		(source.ETag != "" && !migrationCopyETag.MatchString(source.ETag)) ||
		(source.Bucket == s.cfg.Bucket && source.Key == blobKey(generation)) {
		return spi.BlobDigest{}, domain.InvalidInput("invalid staged migration copy")
	}
	copyFrom := (&url.URL{Path: "/" + source.Bucket + "/" + source.Key}).EscapedPath()
	if source.VersionID != "" {
		copyFrom += "?" + url.Values{"versionId": {source.VersionID}}.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.objectURL(blobKey(generation)).String(), http.NoBody)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	req.Header.Set("X-Amz-Copy-Source", copyFrom)
	if source.ETag != "" {
		req.Header.Set("X-Amz-Copy-Source-If-Match", source.ETag)
	}
	req.Header.Set("X-Amz-Content-Sha256", emptySHA256)
	creds, err := s.credentials.snapshot(ctx)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	// Use the AWS SDK signer to cover the copy source and its precondition,
	// without changing request signing for the ordinary storage path.
	if err := awsv4.NewSigner().SignHTTP(ctx, creds, req, emptySHA256, "s3", s.cfg.Region, time.Now().UTC(), func(o *awsv4.SignerOptions) { o.DisableURIPathEscaping = true }); err != nil {
		return spi.BlobDigest{}, err
	}
	transport, ok := s.client.Transport.(signedTransport)
	if !ok {
		return spi.BlobDigest{}, domain.InvalidState("staged copy requires a verified storage transport")
	}
	client := *s.client
	client.Transport = transport.next
	response, err := client.Do(req)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusPreconditionFailed {
		return spi.BlobDigest{}, domain.Conflict("migration source changed before copy")
	}
	if response.StatusCode != http.StatusOK {
		return spi.BlobDigest{}, fmt.Errorf("migration storage copy returned HTTP %d", response.StatusCode)
	}
	// S3 can return HTTP 200 with an embedded Error document.
	var reply struct {
		XMLName xml.Name
		ETag    string
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil || xml.Unmarshal(body, &reply) != nil || reply.XMLName.Local != "CopyObjectResult" || reply.ETag == "" {
		return spi.BlobDigest{}, fmt.Errorf("migration storage copy did not confirm completion")
	}
	return s.verifyMigrationGeneration(ctx, generation, source)
}

func (s *Store) verifyMigrationGeneration(ctx context.Context, key string, source spi.MigrationObjectCopy) (spi.BlobDigest, error) {
	r, err := s.Open(ctx, key)
	if err != nil {
		return spi.BlobDigest{}, err
	}
	defer r.Close()
	h256, h512, h1, hmd5 := sha256.New(), sha512.New(), sha1.New(), md5.New()
	n, err := io.Copy(io.MultiWriter(h256, h512, h1, hmd5), io.LimitReader(r, source.Size+1))
	if err != nil {
		return spi.BlobDigest{}, err
	}
	hash := hex.EncodeToString(h256.Sum(nil))
	if n != source.Size || hash != source.SHA256 {
		return spi.BlobDigest{}, domain.ChecksumMismatch("staged migration bytes do not match inventory")
	}
	return spi.BlobDigest{SizeBytes: n, SHA256: hash, SHA512: hex.EncodeToString(h512.Sum(nil)),
		SHA1: hex.EncodeToString(h1.Sum(nil)), MD5: hex.EncodeToString(hmd5.Sum(nil))}, nil
}
