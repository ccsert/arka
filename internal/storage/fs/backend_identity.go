package fs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/ccsert/arka/internal/spi"
)

func BackendIdentity(raw json.RawMessage) string {
	var cfg Config
	if json.Unmarshal(raw, &cfg) != nil || cfg.RootDir == "" {
		return ""
	}
	abs, err := filepath.Abs(cfg.RootDir)
	if err != nil {
		return ""
	}
	root, err := resolveBackendRoot(abs)
	if err != nil {
		return ""
	}
	return spi.BlobBackendIdentity("fs", root)
}

// Bootstrap can register a root before the driver creates it. Resolve existing
// ancestors, but leave a dangling symlink or inaccessible path undetermined.
func resolveBackendRoot(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, os.ErrNotExist) {
		return resolved, err
	}
	if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	resolved, err = resolveBackendRoot(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(path)), nil
}
