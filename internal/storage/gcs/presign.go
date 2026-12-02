package gcs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/ccsert/arka/internal/spi"
)

type signedStore struct {
	*Store
	account        *serviceAccount
	publicEndpoint *url.URL
}

func (s *signedStore) PresignGet(ctx context.Context, digest string, ttl time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if ttl < time.Second || ttl > 7*24*time.Hour {
		return "", errors.New("invalid GCS download TTL")
	}
	key, err := s.name(digest)
	if err != nil {
		return "", err
	}
	// The XML API serves objects at /bucket/key. All segments here use
	// unreserved URI characters, with a literal slash between segments.
	u := *s.publicEndpoint
	u.Path += "/" + s.bucket + "/" + key
	now := time.Now().UTC()
	date := now.Format("20060102T150405Z")
	scope := now.Format("20060102") + "/auto/storage/goog4_request"
	const algorithm = "GOOG4-RSA-SHA256"
	query := url.Values{
		"X-Goog-Algorithm":     {algorithm},
		"X-Goog-Credential":    {s.account.email + "/" + scope},
		"X-Goog-Date":          {date},
		"X-Goog-Expires":       {strconv.FormatInt(int64(ttl/time.Second), 10)},
		"X-Goog-SignedHeaders": {"host"},
	}
	canonical := "GET\n" + u.EscapedPath() + "\n" + query.Encode() + "\nhost:" + u.Host + "\n\nhost\nUNSIGNED-PAYLOAD"
	message := fmt.Sprintf("%s\n%s\n%s\n%x", algorithm, date, scope, sha256.Sum256([]byte(canonical)))
	sig, err := s.account.sign(message)
	if err != nil {
		return "", errors.New("sign GCS download")
	}
	query.Set("X-Goog-Signature", hex.EncodeToString(sig))
	u.RawQuery = query.Encode()
	return u.String(), nil
}

var _ spi.PresignableBlobStore = (*signedStore)(nil)
