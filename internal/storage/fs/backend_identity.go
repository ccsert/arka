package fs

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	info, err := os.Stat(abs)
	if err != nil {
		return ""
	}
	return directoryIdentity(info)
}
