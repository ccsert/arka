package fs

import (
	"context"
	"github.com/ccsert/arka/internal/domain"
	"io"
	"os"
	"path/filepath"
)

func (s *Store) stageDir(id domain.UploadID) string {
	return filepath.Join(s.root, "staging", id.String())
}
func (s *Store) WritePart(ctx context.Context, id domain.UploadID, part domain.UploadID, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := s.stageDir(id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// A unique part becomes readable through the session only after its PG transaction commits.
	f, err := os.OpenFile(filepath.Join(dir, part.String()), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	for _, path := range []string{dir, filepath.Dir(dir), s.root} {
		if err = syncDirectory(path); err != nil {
			return err
		}
	}
	return nil
}
func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func (s *Store) OpenPart(ctx context.Context, id domain.UploadID, part domain.UploadID) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return os.Open(filepath.Join(s.stageDir(id), part.String()))
}
func (s *Store) ClearParts(ctx context.Context, id domain.UploadID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.RemoveAll(s.stageDir(id))
}
