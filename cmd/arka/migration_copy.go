package main

import (
	"fmt"
	"os"

	"github.com/ccsert/arka/internal/core"
)

func readMigrationCopyInventory(path string) (*core.MigrationCopyInventory, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open migration copy inventory: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&022 != 0 {
		return nil, fmt.Errorf("migration copy inventory must be a regular file not writable by group or others")
	}
	return core.LoadMigrationCopyInventory(f)
}
