package fs

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/spi"
)

func (s *Store) WalkGenerationObjects(ctx context.Context, before time.Time, visit func(spi.GenerationObject) error) error {
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path != root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if path == root {
			return nil
		}
		if entry.IsDir() {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			if len(entry.Name()) != 2 || strings.Count(rel, string(filepath.Separator)) > 1 {
				return fs.SkipDir
			}
			if _, err := hex.DecodeString(entry.Name()); err != nil {
				return fs.SkipDir
			}
			return nil
		}
		key := entry.Name()
		if !entry.Type().IsRegular() || !spi.IsGenerationKey(key) ||
			path != filepath.Join(root, key[:2], key[2:4], key) {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || !info.ModTime().Before(before) {
			return nil
		}
		return visit(spi.GenerationObject{Key: key, SizeBytes: info.Size()})
	})
}
