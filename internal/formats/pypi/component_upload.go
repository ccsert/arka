package pypi

import (
	"bytes"
	"context"
	"io"
	"net/mail"
	"path"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (d *Driver) UploadComponentArchive(ctx context.Context, rt spi.Runtime, repo domain.Repository, _ string, req spi.PutAssetRequest) error {
	filename := req.RelPath
	file, size, cleanup, err := spi.SpoolPackage(req.Body, spi.PackageArchiveLimit)
	if err != nil {
		return err
	}
	defer cleanup()
	var metadata []byte
	kind := "sdist"
	switch {
	case strings.HasSuffix(filename, ".whl"):
		kind = "bdist_wheel"
		metadata, err = spi.ZipPackageFile(file, size, func(name string) bool {
			dir, leaf := path.Split(name)
			return leaf == "METADATA" && strings.HasSuffix(dir, ".dist-info/")
		})
	case strings.HasSuffix(filename, ".zip"):
		metadata, err = spi.ZipPackageFile(file, size, pkgInfoPath)
	case strings.HasSuffix(filename, ".tar.gz") || strings.HasSuffix(filename, ".tgz"):
		metadata, err = spi.GzipPackageFile(file, pkgInfoPath)
	default:
		return domain.InvalidInput("unsupported Python package archive extension")
	}
	if err != nil {
		return err
	}
	message, err := mail.ReadMessage(bytes.NewReader(metadata))
	if err != nil {
		return domain.InvalidInput("Python archive requires package metadata")
	}
	name, version := NormalizeName(message.Header.Get("Name")), strings.TrimSpace(message.Header.Get("Version"))
	if !isValidNormalizedName(name) || version == "" || strings.Contains(version, "/") || !auth.ValidResourcePath(version) {
		return domain.InvalidInput("invalid Python package name or version")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return domain.Internal("rewind Python archive", err)
	}
	req.Repository = repo
	req.RelPath = "packages/" + name + "/" + version + "/" + filename
	req.Coordinate = buildCoord(name, version, filename, kind, message.Header.Get("Requires-Python"))
	req.ContentType = pypiContentType(filename)
	req.Body = file
	_, err = rt.PutAsset(ctx, req)
	return err
}

func pkgInfoPath(name string) bool {
	return name == "PKG-INFO" || strings.Count(name, "/") == 1 && path.Base(name) == "PKG-INFO"
}
