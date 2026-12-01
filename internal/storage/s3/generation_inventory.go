package s3

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"path"
	"time"

	"github.com/ccsert/arka/internal/spi"
)

type generationInventoryPage struct {
	XMLName   xml.Name `xml:"ListBucketResult"`
	Truncated bool     `xml:"IsTruncated"`
	NextToken string   `xml:"NextContinuationToken"`
	Objects   []struct {
		Key          string
		Size         int64
		LastModified time.Time
	} `xml:"Contents"`
}

func (s *Store) WalkGenerationObjects(ctx context.Context, before time.Time, visit func(spi.GenerationObject) error) error {
	token := ""
	for {
		page, err := s.generationPage(ctx, token)
		if err != nil {
			return err
		}
		for _, object := range page.Objects {
			key := path.Base(object.Key)
			if !spi.IsGenerationKey(key) || object.Key != blobKey(key) ||
				object.LastModified.IsZero() || !object.LastModified.Before(before) {
				continue
			}
			if err := visit(spi.GenerationObject{Key: key, SizeBytes: object.Size}); err != nil {
				return err
			}
		}
		if !page.Truncated {
			return nil
		}
		if page.NextToken == "" || page.NextToken == token {
			return fmt.Errorf("S3 inventory returned an invalid continuation token")
		}
		token = page.NextToken
	}
}

func (s *Store) generationPage(ctx context.Context, token string) (generationInventoryPage, error) {
	var page generationInventoryPage
	target := s.bucketURL()
	q := target.Query()
	q.Set("list-type", "2")
	q.Set("prefix", "blobs/")
	if token != "" {
		q.Set("continuation-token", token)
	}
	target.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return page, err
	}
	s.signV4(req, emptySHA256)
	resp, err := s.client.Do(req)
	if err != nil {
		return page, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return page, fmt.Errorf("list S3 blob generations returned HTTP %d", resp.StatusCode)
	}
	err = xml.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&page)
	return page, err
}
