package alpine

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"hash"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type apkPackage struct {
	Name, Version, Arch string
	Record              string
}

func (p apkPackage) filename() string { return p.Name + "-" + p.Version + ".apk" }

// hashingReader preserves io.ByteReader, so gzip consumes exactly one member.
type hashingReader struct {
	*bufio.Reader
	digest hash.Hash
}

func (r hashingReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	_, _ = r.digest.Write(p[:n])
	return n, err
}

func (r hashingReader) ReadByte() (byte, error) {
	b, err := r.Reader.ReadByte()
	if err == nil {
		_, _ = r.digest.Write([]byte{b})
	}
	return b, err
}

func parseAPK(body io.Reader, packageSize int64) (apkPackage, error) {
	// APK v2 separates signatures, control and data into individual gzip members.
	input := bufio.NewReader(body)
	for member := 0; member < 8; member++ {
		digest := sha1.New()
		gz, err := gzip.NewReader(hashingReader{Reader: input, digest: digest})
		if err != nil {
			break
		}
		gz.Multistream(false)
		info, err := scanControl(gz)
		gz.Close()
		if err != nil {
			return apkPackage{}, err
		}
		if info != nil {
			return indexRecord(info, packageSize, digest.Sum(nil))
		}
	}
	return apkPackage{}, domain.InvalidInput("APK is missing a valid .PKGINFO")
}

func scanControl(gz io.Reader) ([]byte, error) {
	const maxControl = 8 << 20
	limited := &io.LimitedReader{R: gz, N: maxControl + 1}
	tr := tar.NewReader(limited)
	var info []byte
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, domain.InvalidInput("invalid APK control tar")
		}
		if strings.TrimPrefix(header.Name, "./") == ".PKGINFO" {
			if info != nil || header.Size > 1<<20 {
				return nil, domain.InvalidInput("invalid APK .PKGINFO")
			}
			info, err = io.ReadAll(tr)
			if err != nil {
				return nil, domain.InvalidInput("truncated APK .PKGINFO")
			}
		}
	}
	if _, err := io.Copy(io.Discard, limited); err != nil || limited.N == 0 {
		return nil, domain.InvalidInput("invalid APK control gzip stream")
	}
	return info, nil
}

func indexRecord(info []byte, size int64, digest []byte) (apkPackage, error) {
	values := make(map[string][]string)
	for _, line := range strings.Split(string(info), "\n") {
		key, val, ok := strings.Cut(line, "=")
		if ok {
			key = strings.TrimSpace(key)
			values[key] = append(values[key], strings.TrimSpace(val))
		}
	}
	first := func(key string) string {
		return strings.Join(values[key], " ")
	}
	p := apkPackage{Name: first("pkgname"), Version: first("pkgver"), Arch: first("arch")}
	if !spi.ValidPackagePart(p.Name) || !spi.ValidPackagePart(p.Version) || !spi.ValidPackagePart(p.Arch) || !apkName.MatchString(p.filename()) {
		return p, domain.InvalidInput("invalid APK identity")
	}
	installed, _ := strconv.ParseUint(first("size"), 10, 64)
	var out strings.Builder
	fmt.Fprintf(&out, "C:Q1%s\nP:%s\nV:%s\nA:%s\nS:%d\nI:%d\n", base64.StdEncoding.EncodeToString(digest), p.Name, p.Version, p.Arch, size, installed)
	for _, field := range [][2]string{{"T", "pkgdesc"}, {"U", "url"}, {"L", "license"}, {"o", "origin"}, {"t", "builddate"}, {"c", "commit"}, {"D", "depend"}, {"p", "provides"}} {
		value := first(field[1])
		if value != "" && !strings.ContainsAny(value, "\r\x00") {
			fmt.Fprintf(&out, "%s:%s\n", field[0], value)
		}
	}
	p.Record = out.String()
	return p, nil
}

func readStoredAPK(ctx context.Context, rt spi.Runtime, repo domain.Repository, assetPath string) (apkPackage, error) {
	asset, body, err := spi.ReadAssetGuarded(ctx, rt, repo, assetPath)
	if err != nil {
		return apkPackage{}, err
	}
	defer body.Close()
	return parseAPK(body, asset.SizeBytes)
}

func walkPackages(ctx context.Context, rt spi.Runtime, repo domain.Repository, prefix string, visit func(apkPackage) error) error {
	return spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(asset domain.Asset) error {
		if !strings.HasSuffix(asset.Path, ".apk") || !strings.HasPrefix(asset.Path, prefix) || (prefix != "" && path.Dir(asset.Path)+"/" != prefix) {
			return nil
		}
		pkg, err := readStoredAPK(ctx, rt, repo, asset.Path)
		if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeQuarantined) || domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return visit(pkg)
	})
}

func (*Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	var count int64
	err := walkPackages(ctx, rt, repo, "", func(apkPackage) error { count++; return nil })
	return spi.ReindexResult{ArtifactsIndexed: count, Detail: "APK indexes are built from the current package set"}, err
}

func indexArchive(records []apkPackage) ([]byte, error) {
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tw := tar.NewWriter(gz)
	var index strings.Builder
	for _, p := range records {
		index.WriteString(p.Record)
		index.WriteByte('\n')
	}
	for _, entry := range [][2]string{{"DESCRIPTION", "Arka Alpine repository\n"}, {"APKINDEX", index.String()}} {
		if err := tw.WriteHeader(&tar.Header{Name: entry[0], Mode: 0644, Size: int64(len(entry[1]))}); err != nil {
			return nil, err
		}
		if _, err := io.WriteString(tw, entry[1]); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

func parseIndex(data []byte) ([]apkPackage, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, domain.UpstreamError("invalid APKINDEX gzip", err)
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, 2*spi.PackageMetadataLimit))
	for {
		header, err := tr.Next()
		if err != nil {
			return nil, domain.UpstreamError("APKINDEX entry is missing", err)
		}
		if header.Name != "APKINDEX" {
			continue
		}
		raw, err := io.ReadAll(http.MaxBytesReader(nil, io.NopCloser(tr), spi.PackageMetadataLimit))
		if err != nil {
			return nil, domain.UpstreamError("invalid APKINDEX entry", err)
		}
		var packages []apkPackage
		for _, record := range strings.Split(string(raw), "\n\n") {
			p := apkPackage{Record: strings.TrimSpace(record) + "\n"}
			for _, line := range strings.Split(record, "\n") {
				switch {
				case strings.HasPrefix(line, "P:"):
					p.Name = line[2:]
				case strings.HasPrefix(line, "V:"):
					p.Version = line[2:]
				}
			}
			if spi.ValidPackagePart(p.Name) && spi.ValidPackagePart(p.Version) && apkName.MatchString(p.filename()) {
				packages = append(packages, p)
			}
		}
		return packages, nil
	}
}

func serveIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, rel string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	prefix := path.Dir(rel) + "/"
	var records []apkPackage
	seen := map[string]bool{}
	add := func(p apkPackage) error {
		if !seen[p.filename()] {
			records = append(records, p)
			seen[p.filename()] = true
		}
		return nil
	}
	for _, member := range members {
		if member.Type == domain.RepoTypeHosted {
			hostedPrefix := prefix
			if strings.Count(rel, "/") == 1 {
				hostedPrefix = defaultPrefix + "/" + prefix
			}
			if err := walkPackages(ctx, rt, member, hostedPrefix, add); err != nil {
				return err
			}
			continue
		}
		raw, err := spi.ReadPackageMetadata(ctx, rt, member, rel)
		if req.Repository.Type == domain.RepoTypeGroup && (domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden)) {
			continue
		}
		if err != nil {
			return err
		}
		if req.Repository.Type == domain.RepoTypeProxy {
			spi.ServePackageData(w, r, "application/gzip", raw)
			return nil
		}
		pkgs, err := parseIndex(raw)
		if err != nil {
			return err
		}
		for _, pkg := range pkgs {
			visible, err := spi.PackageIndexVisible(ctx, rt, member, prefix+pkg.filename())
			if err != nil {
				return err
			}
			if visible {
				_ = add(pkg)
			}
		}
	}
	data, err := indexArchive(records)
	if err != nil {
		return err
	}
	spi.ServePackageData(w, r, "application/gzip", data)
	return nil
}
