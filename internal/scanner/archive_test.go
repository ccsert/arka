package scanner

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareTargetConfinesExtraction(t *testing.T) {
	for _, tc := range []struct {
		name, entry string
		budget      int64
		wantLimit   bool
	}{
		{"workspace quota", "package.json", 8, true},
		{"outside workspace", "../artifact.txt", 1024, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			payload, err := os.Create(filepath.Join(dir, "artifact.zip"))
			if err != nil {
				t.Fatal(err)
			}
			archive := zip.NewWriter(payload)
			entry, err := archive.Create(tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := entry.Write([]byte(strings.Repeat("a", 16))); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(archive.Close(), payload.Close()); err != nil {
				t.Fatal(err)
			}
			_, err = prepareTarget(t.Context(), dir, "artifact.zip", &tc.budget)
			if err == nil || errors.Is(err, errDisk) != tc.wantLimit {
				t.Fatalf("unexpected extraction result %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "artifact.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("extraction escaped its root: %v", err)
			}
		})
	}
}
