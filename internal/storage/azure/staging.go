package azure

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	partTimeout    = 2 * time.Minute
	cleanupTimeout = time.Minute
	listPageSize   = int32(1000)
)

func (s *Store) stagingPrefix(id domain.UploadID) string {
	return s.withPrefix("staging/" + id.String() + "/")
}

func (s *Store) WritePart(ctx context.Context, id, part domain.UploadID, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, partTimeout)
	defer cancel()
	object := s.container.NewBlockBlobClient(s.stagingPrefix(id) + part.String())
	_, err := object.UploadBuffer(ctx, data, nil)
	return backendError("write staged upload part", err)
}

func (s *Store) OpenPart(ctx context.Context, id, part domain.UploadID) (io.ReadCloser, error) {
	ctx, cancel := context.WithTimeout(ctx, partTimeout)
	object := s.container.NewBlobClient(s.stagingPrefix(id) + part.String())
	response, err := object.DownloadStream(ctx, nil)
	if err != nil {
		cancel()
		return nil, backendError("open staged upload part", err)
	}
	return &partReader{ReadCloser: response.NewRetryReader(ctx, nil), cancel: cancel}, nil
}

type partReader struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r *partReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err == io.EOF {
		return n, err
	}
	return n, backendError("read staged upload part", err)
}

func (r *partReader) Close() error {
	defer r.cancel()
	return backendError("close staged upload part", r.ReadCloser.Close())
}

func (s *Store) ClearParts(ctx context.Context, id domain.UploadID) error {
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	prefix := s.stagingPrefix(id)
	for marker := ""; ; {
		page, err := s.listPage(ctx, prefix, marker)
		if err != nil {
			return err
		}
		removed := false
		if page.Segment != nil {
			for _, object := range page.Segment.BlobItems {
				if object == nil || object.Name == nil {
					return domain.StorageError("invalid Azure Blob staging entry", nil)
				}
				name := *object.Name
				suffix, ok := strings.CutPrefix(name, prefix)
				part, err := domain.ParseUploadID(suffix)
				if !ok || err != nil || part.String() != suffix {
					return domain.StorageError("unexpected Azure Blob staging object name", nil)
				}
				_, err = s.container.NewBlobClient(name).Delete(ctx, nil)
				if err != nil && !statusIs(err, http.StatusNotFound, 0, "") {
					return backendError("delete staged upload part", err)
				}
				removed = true
			}
		}
		next, err := nextMarker(page, marker)
		if err != nil || next == "" {
			return err
		}
		// A continuation marker can refer to an entry just deleted.
		marker = next
		if removed {
			marker = ""
		}
	}
}

func (s *Store) listPage(ctx context.Context, prefix, marker string) (container.ListBlobsFlatResponse, error) {
	opts := &container.ListBlobsFlatOptions{Prefix: &prefix, MaxResults: new(listPageSize)}
	if marker != "" {
		opts.Marker = &marker
	}
	page, err := s.container.NewListBlobsFlatPager(opts).NextPage(ctx)
	return page, backendError("list blobs", err)
}

func nextMarker(page container.ListBlobsFlatResponse, previous string) (string, error) {
	if page.NextMarker == nil || *page.NextMarker == "" {
		return "", nil
	}
	if *page.NextMarker == previous {
		return "", domain.StorageError("Azure Blob listing did not advance", nil)
	}
	return *page.NextMarker, nil
}

var _ spi.StagingStore = (*Store)(nil)
