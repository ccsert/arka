package composer

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const maxArchiveBytes = 512 << 20
const maxManifestBytes = 1 << 20

type manifest struct {
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Type        string            `json:"type"`
	Description string            `json:"description"`
	License     json.RawMessage   `json:"license,omitempty"`
	Require     map[string]string `json:"require"`
	Autoload    json.RawMessage   `json:"autoload,omitempty"`
}

func withArchive(body io.Reader, inspect func(*os.File, manifest) error) error {
	f, err := os.CreateTemp("", "arka-composer-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	size, err := io.Copy(f, io.LimitReader(body, maxArchiveBytes+1))
	if err != nil {
		return err
	}
	if size > maxArchiveBytes {
		return &domain.Error{Code: domain.ErrCodeInvalidInput, Status: 413, Message: "Composer distribution too large"}
	}
	z, err := zip.NewReader(f, size)
	if err != nil {
		return domain.InvalidInput("invalid Composer ZIP")
	}
	var root, nested *zip.File
	nestedCount := 0
	for _, entry := range z.File {
		if !entry.Mode().IsRegular() {
			continue
		}
		dir, name, nestedPath := strings.Cut(entry.Name, "/")
		switch {
		case entry.Name == "composer.json":
			if root != nil {
				return domain.InvalidInput("multiple root composer.json files")
			}
			root = entry
		case nestedPath && name == "composer.json" && dir != "" && dir != "." && dir != ".." && !strings.Contains(dir, "\\"):
			nested = entry
			nestedCount++
		}
	}
	if root == nil && nestedCount == 1 {
		root = nested
	}
	if root == nil {
		return domain.InvalidInput("expected one composer.json at ZIP root or one directory below")
	}
	rc, err := root.Open()
	if err != nil {
		return domain.InvalidInput("cannot open composer.json")
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
	var meta manifest
	if err != nil || len(raw) > maxManifestBytes || json.Unmarshal(raw, &meta) != nil {
		return domain.InvalidInput("invalid composer.json")
	}
	vendor, name, ok := strings.Cut(meta.Name, "/")
	if !ok || !validPackage(vendor, name) {
		return domain.InvalidInput("composer.json must contain a valid vendor/package name")
	}
	if meta.Type == "" {
		meta.Type = "library"
	}
	if meta.Require == nil {
		meta.Require = map[string]string{}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return inspect(f, meta)
}

func storeArchive(ctx context.Context, rt spi.Runtime, repo domain.Repository, body io.Reader, expected *spi.Coordinate, sha string) (asset domain.Asset, err error) {
	err = withArchive(body, func(f *os.File, meta manifest) error {
		vendor, name, _ := strings.Cut(meta.Name, "/")
		if expected != nil {
			if vendor != expected.Namespace || name != expected.Name || (meta.Version != "" && meta.Version != expected.Version) {
				return domain.InvalidInput("upload path does not match composer.json")
			}
			meta.Version = expected.Version
		}
		if !validVersion(meta.Version) {
			return domain.InvalidInput("a valid Composer version is required")
		}
		attrs, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		coord := &spi.Coordinate{Namespace: vendor, Name: name, Version: meta.Version, Attributes: attrs}
		asset, err = rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: distPath(coord), ContentType: "application/zip", Body: f,
			Coordinate: coord, ExpectedSHA256: sha})
		return err
	})
	return asset, err
}
