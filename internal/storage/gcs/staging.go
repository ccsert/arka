package gcs

import (
	"bytes"
	"context"
	"errors"
	"hash/crc32"
	"io"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const partTimeout = 2 * time.Minute

func (s *Store) stagingPrefix(id domain.UploadID) string {
	return s.withPrefix("uploads/" + id.String() + "/")
}

func (s *Store) WritePart(ctx context.Context, id, part domain.UploadID, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, partTimeout)
	defer cancel()
	return s.insert(ctx, s.stagingPrefix(id)+part.String(), bytes.NewReader(data), int64(len(data)), crc32.Checksum(data, castagnoli))
}

func (s *Store) OpenPart(ctx context.Context, id, part domain.UploadID) (io.ReadCloser, error) {
	ctx, cancel := context.WithTimeout(ctx, partTimeout)
	body, err := s.open(ctx, s.stagingPrefix(id)+part.String(), "")
	if err != nil {
		cancel()
		return nil, err
	}
	return &partReader{ReadCloser: body, cancel: cancel}, nil
}

type partReader struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r *partReader) Close() error {
	defer r.cancel()
	return r.ReadCloser.Close()
}

func (s *Store) ClearParts(ctx context.Context, id domain.UploadID) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	prefix := s.stagingPrefix(id)
	// PostgreSQL runs repeated sweeps through the quiet period. Each pass
	// lists server-side, including parts uploaded before a DB write rolled back.
	err := s.walkObjects(ctx, prefix, func(object objectMetadata) error {
		suffix, ok := strings.CutPrefix(object.Name, prefix)
		part, err := domain.ParseUploadID(suffix)
		if !ok || err != nil || part.String() != suffix {
			return errors.New("unexpected GCS staging object name")
		}
		return s.delete(ctx, object.Name)
	})
	if confirmedNotFound(err) {
		// A deleted bucket has no remaining parts to sweep.
		return nil
	}
	return err
}

var _ spi.StagingStore = (*Store)(nil)
