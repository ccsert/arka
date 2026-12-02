package gcs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"time"

	"github.com/ccsert/arka/internal/spi"
)

const (
	maxListingPages = 10_000
	maxPageBytes    = 8 << 20
)

func (s *Store) walkObjects(ctx context.Context, prefix string, visit func(objectMetadata) error) error {
	u := s.objectsURL()
	query := url.Values{"prefix": {prefix}, "maxResults": {"1000"}, "fields": {"nextPageToken,items(name,size,updated)"}}
	seen := make(map[string]struct{})
	for range maxListingPages {
		u.RawQuery = query.Encode()
		page, next, err := s.listPage(ctx, u)
		if err != nil {
			return err
		}
		if next != "" {
			if _, duplicate := seen[next]; duplicate {
				return errors.New("GCS listing repeated a page token")
			}
			seen[next] = struct{}{}
		}
		for _, item := range page {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := visit(item); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		query.Set("pageToken", next)
	}
	return errors.New("GCS listing exceeded the page limit")
}

func (s *Store) listPage(ctx context.Context, u *url.URL) ([]objectMetadata, string, error) {
	ctx, cancel := context.WithTimeout(ctx, partTimeout)
	defer cancel()
	resp, err := s.request(ctx, "list objects", http.MethodGet, u, nil, nil, 0, http.StatusOK)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	var page struct {
		Items []objectMetadata `json:"items"`
		Next  string           `json:"nextPageToken"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes+1))
	if err != nil {
		return nil, "", transportError(ctx, "read object listing")
	}
	if len(data) > maxPageBytes || json.Unmarshal(data, &page) != nil {
		return nil, "", errors.New("invalid GCS object listing")
	}
	return page.Items, page.Next, nil
}

func (s *Store) WalkGenerationObjects(ctx context.Context, before time.Time, visit func(spi.GenerationObject) error) error {
	return s.walkObjects(ctx, s.withPrefix("blobs/"), func(object objectMetadata) error {
		key := path.Base(object.Name)
		if !spi.IsGenerationKey(key) {
			return nil
		}
		name, _ := s.name(key)
		if object.Name != name || object.Updated.IsZero() || !object.Updated.Before(before) ||
			object.Size == nil || *object.Size < 0 {
			return nil
		}
		return visit(spi.GenerationObject{Key: key, SizeBytes: *object.Size})
	})
}

var _ spi.GenerationObjectInventory = (*Store)(nil)
