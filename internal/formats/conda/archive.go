package conda

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"encoding/json"
	"io"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const maxPackage = 16 << 30

type packageInfo struct {
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	Build         string   `json:"build"`
	BuildNumber   int64    `json:"build_number"`
	Depends       []string `json:"depends"`
	Constrains    []string `json:"constrains,omitempty"`
	MD5           string   `json:"md5,omitempty"`
	SHA256        string   `json:"sha256,omitempty"`
	Size          int64    `json:"size"`
	Subdir        string   `json:"subdir"`
	License       string   `json:"license,omitempty"`
	Noarch        string   `json:"noarch,omitempty"`
	Timestamp     int64    `json:"timestamp,omitempty"`
	Features      string   `json:"features,omitempty"`
	TrackFeatures string   `json:"track_features,omitempty"`
	LicenseFamily string   `json:"license_family,omitempty"`
}

func identityFromFilename(subdir, file string) (packageInfo, bool) {
	stem := strings.TrimSuffix(file, archiveSuffix(file))
	beforeBuild, build, ok := splitLast(stem, "-")
	name, version, hasVersion := splitLast(beforeBuild, "-")
	buildFields := strings.Split(build, "_")
	number, _ := strconv.ParseInt(buildFields[len(buildFields)-1], 10, 64)
	return packageInfo{Name: name, Version: version, Build: build, BuildNumber: number, Depends: []string{}, Subdir: subdir},
		ok && hasVersion && spi.ValidPackagePart(name) && spi.ValidPackagePart(version) && spi.ValidPackagePart(build)
}

func splitLast(value, delim string) (string, string, bool) {
	if i := strings.LastIndex(value, delim); i >= 0 {
		return value[:i], value[i+1:], true
	}
	return "", "", false
}

func decodeIndex(body io.Reader) (packageInfo, error) {
	var pkg packageInfo
	raw, err := io.ReadAll(io.LimitReader(body, 1<<20+1))
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &pkg) != nil {
		return pkg, domain.InvalidInput("invalid Conda info/index.json")
	}
	return pkg, nil
}

func tarIndex(body io.Reader) (packageInfo, error) {
	tr := tar.NewReader(io.LimitReader(body, 32<<30))
	for {
		header, err := tr.Next()
		if err != nil {
			return packageInfo{}, domain.InvalidInput("Conda package is missing info/index.json")
		}
		if strings.TrimPrefix(header.Name, "./") == "info/index.json" {
			return decodeIndex(tr)
		}
	}
}

func zipIndex(body io.ReaderAt, size int64, fallback packageInfo) (packageInfo, error) {
	container, err := zip.NewReader(body, size)
	if err != nil {
		return packageInfo{}, domain.InvalidInput("invalid .conda ZIP")
	}
	zstd := false
	for _, entry := range container.File {
		switch {
		case entry.Name == "info/index.json":
			stream, err := entry.Open()
			if err != nil {
				return packageInfo{}, domain.InvalidInput("cannot open Conda index")
			}
			defer stream.Close()
			return decodeIndex(stream)
		case strings.HasPrefix(entry.Name, "info-"):
			switch {
			case strings.HasSuffix(entry.Name, ".tar.zst"):
				zstd = true
			case strings.HasSuffix(entry.Name, ".tar"), strings.HasSuffix(entry.Name, ".tar.gz"):
				stream, err := entry.Open()
				if err != nil {
					return packageInfo{}, domain.InvalidInput("cannot open Conda info archive")
				}
				defer stream.Close()
				if strings.HasSuffix(entry.Name, ".gz") {
					gz, err := gzip.NewReader(stream)
					if err != nil {
						return packageInfo{}, domain.InvalidInput("invalid Conda info gzip")
					}
					defer gz.Close()
					return tarIndex(gz)
				}
				return tarIndex(stream)
			}
		}
	}
	if zstd {
		return fallback, nil
	}
	return packageInfo{}, domain.InvalidInput("Conda ZIP is missing its info archive")
}

func readIndex(file interface {
	io.Reader
	io.ReaderAt
}, size int64, rel string) (packageInfo, error) {
	subdir, name, _ := strings.Cut(rel, "/")
	fallback, valid := identityFromFilename(subdir, name)
	if !valid {
		return packageInfo{}, domain.InvalidInput("invalid Conda package identity")
	}
	var pkg packageInfo
	var err error
	if strings.HasSuffix(name, ".tar.bz2") {
		pkg, err = tarIndex(bzip2.NewReader(file))
	} else {
		pkg, err = zipIndex(file, size, fallback)
	}
	if err != nil {
		return pkg, err
	}
	return validateIndex(pkg, rel)
}

func validateIndex(pkg packageInfo, rel string) (packageInfo, error) {
	subdir, name, _ := strings.Cut(rel, "/")
	fallback, valid := identityFromFilename(subdir, name)
	if !valid {
		return pkg, domain.InvalidInput("invalid Conda package identity")
	}
	if pkg.Subdir == "" {
		pkg.Subdir = subdir
	}
	if pkg.Depends == nil {
		pkg.Depends = []string{}
	}
	if pkg.Name != fallback.Name || pkg.Version != fallback.Version || pkg.Build != fallback.Build || pkg.Subdir != subdir {
		return pkg, domain.InvalidInput("Conda package metadata differs from its path")
	}
	return pkg, nil
}
