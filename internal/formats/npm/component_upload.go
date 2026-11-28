package npm

import (
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var componentPackageName = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)

// UploadComponentArchive uses the same packument merge and atomic writes as npm publish.
func (d *Driver) UploadComponentArchive(ctx context.Context, rt spi.Runtime, repo domain.Repository, baseURL string, file spi.PutAssetRequest) error {
	var payload publishPayload
	defer payload.close()
	att := attachment{
		contentType: "application/gzip", expectedSHA256: file.ExpectedSHA256, expectedSHA1: file.ExpectedSHA1, expectedMD5: file.ExpectedMD5,
	}
	if err := payload.spool(&att, io.LimitReader(file.Body, spi.PackageArchiveLimit+1)); err != nil {
		return domain.InvalidInput("invalid npm archive")
	}
	if att.size > spi.PackageArchiveLimit {
		return domain.InvalidInput("npm archive exceeds the size limit")
	}
	metadata, err := spi.GzipPackageFile(io.NewSectionReader(payload.file, 0, att.size), func(path string) bool { return path == "package/package.json" })
	if err != nil {
		return err
	}
	var manifest map[string]json.RawMessage
	if json.Unmarshal(metadata, &manifest) != nil {
		return domain.InvalidInput("npm archive requires package/package.json")
	}
	var pkg, version string
	_ = json.Unmarshal(manifest["name"], &pkg)
	_ = json.Unmarshal(manifest["version"], &version)
	if len(pkg) > 214 || len(version) > 128 || !componentPackageName.MatchString(pkg) || !spi.ValidPackageSemver(version) ||
		!strings.HasSuffix(file.RelPath, ".tgz") {
		return domain.InvalidInput("invalid npm package name, version or archive extension")
	}
	scope, pkgName := splitScopeAndName(pkg)
	req := spi.ProtocolRequest{Repository: repo, BaseURL: baseURL}
	packument := map[string]json.RawMessage{
		"name":      mustMarshalRaw(pkg),
		"versions":  mustMarshalRaw(map[string]map[string]json.RawMessage{version: manifest}),
		"dist-tags": mustMarshalRaw(map[string]string{"latest": version}),
	}
	return d.publish(ctx, req, pkg, scope, pkgName, rt, packument, map[string]attachment{defaultTarballFilename(pkgName, version): att}, payload.file)
}
