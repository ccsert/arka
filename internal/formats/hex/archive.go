package hex

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func readPackage(body io.Reader) (map[string]any, error) {
	tr := tar.NewReader(body)
	var version, raw []byte
	hasContents := false
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, domain.InvalidInput("invalid Hex tarball")
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		switch strings.TrimPrefix(header.Name, "./") {
		case "VERSION":
			if version != nil {
				return nil, domain.InvalidInput("duplicate Hex tarball VERSION")
			}
			version, err = spi.ReadArchiveMetadata(tr)
		case "metadata.config":
			if raw != nil {
				return nil, domain.InvalidInput("duplicate Hex tarball metadata.config")
			}
			raw, err = spi.ReadArchiveMetadata(tr)
		case "contents.tar.gz":
			if hasContents {
				return nil, domain.InvalidInput("duplicate Hex tarball contents")
			}
			var gz *gzip.Reader
			gz, err = gzip.NewReader(tr)
			if err != nil {
				return nil, domain.InvalidInput("invalid Hex tarball contents")
			}
			gz.Close()
			hasContents = true
		}
		if err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(string(version)) != "3" || raw == nil || !hasContents {
		return nil, domain.InvalidInput("Hex tarball requires VERSION 3, metadata.config, and contents.tar.gz")
	}
	return readTerms(raw)
}

func storeArchive(ctx context.Context, rt spi.Runtime, repo domain.Repository, c *spi.Coordinate, body io.Reader, sha string, principal *domain.Principal) (domain.Asset, *spi.Coordinate, error) {
	f, _, cleanup, err := spi.SpoolPackage(body, spi.PackageArchiveLimit)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	defer cleanup()
	meta, err := readPackage(f)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	name, _ := meta["name"].(string)
	version, _ := meta["version"].(string)
	if !namePattern.MatchString(name) || !spi.ValidPackageSemver(version) || (c != nil && (c.Name != name || c.Version != version)) {
		return domain.Asset{}, nil, domain.InvalidInput("Hex metadata identity differs from the tarball path")
	}
	c = &spi.Coordinate{Name: name, Version: version}
	p := archivePath(c)
	if principal != nil {
		ctx = spi.ProtocolAssetContext(ctx, rt, repo, p)
		if err := rt.Authorize(ctx, *principal, repo, domain.PermWrite); err != nil {
			return domain.Asset{}, nil, err
		}
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	asset, err := spi.StorePackageArchive(ctx, rt, repo, p, archiveType, sha, f, c, spi.PackageCompanion{Path: p + ".json", ContentType: "application/json", Data: data})
	return asset, c, err
}
