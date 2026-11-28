package hex

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const innerChecksumField = "_inner_checksum"

func readPackage(body *os.File) (map[string]any, error) {
	tr := tar.NewReader(body)
	var version, raw, checksum []byte
	var contents *io.SectionReader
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
		case "CHECKSUM":
			if checksum != nil || header.Size != 2*sha256.Size {
				return nil, domain.InvalidInput("invalid Hex tarball CHECKSUM")
			}
			checksum, err = spi.ReadArchiveMetadata(tr)
		case "contents.tar.gz":
			if contents != nil {
				return nil, domain.InvalidInput("duplicate Hex tarball contents")
			}
			offset, err := body.Seek(0, io.SeekCurrent)
			if err != nil {
				return nil, err
			}
			contents = io.NewSectionReader(body, offset, header.Size)
			gz, err := gzip.NewReader(io.NewSectionReader(contents, 0, header.Size))
			if err != nil {
				return nil, domain.InvalidInput("invalid Hex tarball contents")
			}
			gz.Close()
		}
		if err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(string(version)) != "3" || raw == nil || contents == nil {
		return nil, domain.InvalidInput("Hex tarball requires VERSION 3, metadata.config, and contents.tar.gz")
	}
	meta, err := readTerms(raw)
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	_, _ = sum.Write(version)
	_, _ = sum.Write(raw)
	if n, err := io.Copy(sum, contents); err != nil || n != contents.Size() {
		return nil, domain.InvalidInput("invalid Hex tarball contents")
	}
	inner := hex.EncodeToString(sum.Sum(nil))
	if checksum != nil && !strings.EqualFold(string(checksum), inner) {
		return nil, domain.ChecksumMismatch("Hex tarball inner checksum mismatch")
	}
	meta[innerChecksumField] = inner
	return meta, nil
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
	if !namePattern.MatchString(name) || !spi.ValidPackageSemver(version) || (c != nil && (c.Name != name || (c.Version != "" && c.Version != version))) {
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
