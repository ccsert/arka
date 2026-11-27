package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"github.com/ccsert/arka/internal/domain"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func stagingPrefix(id domain.UploadID) string { return "staging/" + id.String() + "/" }
func (s *Store) stagingRequest(ctx context.Context, method string, target *url.URL, data []byte) (io.ReadCloser, error) {
	var body io.Reader
	if len(data) > 0 {
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(data)
	s.signV4(req, hex.EncodeToString(hash[:]))
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		resp.Body.Close()
		return nil, fmt.Errorf("staging %s returned HTTP %d", method, resp.StatusCode)
	}
	return resp.Body, nil
}
func (s *Store) WritePart(ctx context.Context, id domain.UploadID, part domain.UploadID, data []byte) error {
	rc, err := s.stagingRequest(ctx, http.MethodPut, s.objectURL(stagingPrefix(id)+part.String()), data)
	if err != nil {
		return err
	}
	return rc.Close()
}
func (s *Store) OpenPart(ctx context.Context, id domain.UploadID, part domain.UploadID) (io.ReadCloser, error) {
	return s.stagingRequest(ctx, http.MethodGet, s.objectURL(stagingPrefix(id)+part.String()), nil)
}
func (s *Store) ClearParts(ctx context.Context, id domain.UploadID) error {
	prefix := stagingPrefix(id)
	// Restart at the first page after deleting it. No continuation token outlives its objects.
	for {
		target := s.bucketURL()
		q := target.Query()
		q.Set("list-type", "2")
		q.Set("prefix", prefix)
		q.Set("max-keys", "1000")
		target.RawQuery = q.Encode()
		rc, err := s.stagingRequest(ctx, http.MethodGet, target, nil)
		if err != nil {
			return err
		}
		var page struct {
			XMLName xml.Name `xml:"ListBucketResult"`
			Keys    []string `xml:"Contents>Key"`
		}
		err = xml.NewDecoder(io.LimitReader(rc, 4<<20)).Decode(&page)
		rc.Close()
		if err != nil {
			return err
		}
		if len(page.Keys) == 0 {
			return nil
		}
		for _, key := range page.Keys {
			suffix, ok := strings.CutPrefix(key, prefix)
			part, parseErr := domain.ParseUploadID(suffix)
			if !ok || parseErr != nil || part.String() != suffix {
				return fmt.Errorf("unexpected staging object prefix")
			}
			rc, err = s.stagingRequest(ctx, http.MethodDelete, s.objectURL(key), nil)
			if err != nil {
				return err
			}
			rc.Close()
		}
	}
}
