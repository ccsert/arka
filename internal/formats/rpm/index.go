package rpm

import (
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	repomdPath  = "repodata/repomd.xml"
	maxMetadata = 64 << 20
)

var metadataKinds = []string{"primary", "filelists", "other"}

type metadataFile struct {
	path        string
	contentType string
	raw         []byte
}

func serveMetadata(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) error {
	p, ctx := req.RelPath, r.Context()
	signer, _ := rt.(spi.MetadataSigner)
	if p == repomdPath+".key" || p == "RPM-GPG-KEY" {
		if signer == nil {
			return domain.NotFound("RPM signing key not found")
		}
		data, ok, err := signer.PublicKeyArmored(ctx, req.Repository)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("RPM signing key not found")
		}
		serveBytes(w, r, "application/pgp-keys", data)
		return nil
	}
	if !strings.HasPrefix(p, "repodata/") {
		return domain.NotFound("RPM resource not found")
	}
	if req.Repository.Type == domain.RepoTypeProxy {
		return serveProxyMetadata(w, r, rt, req.Repository, p)
	}
	signed := p == repomdPath+".asc"
	if signed {
		if signer == nil {
			return domain.NotFound("RPM signature not found")
		}
		_, ok, err := signer.PublicKeyArmored(ctx, req.Repository)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("RPM signature not found")
		}
		p = repomdPath
	}
	exact := p == repomdPath
	if !exact && !isGeneratedPath(p) {
		return domain.NotFound("RPM metadata not found")
	}
	// Reindexed content-addressed objects can continue to serve older repomd clients.
	if !exact && req.Repository.Type == domain.RepoTypeHosted && hashedMetadata(p) {
		err := spi.ServeAsset(w, r, rt, req.Repository, p, spi.ServeAssetOptions{ContentTypeOverride: "application/gzip"})
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
	}
	repos, err := repositories(ctx, req, rt)
	if err != nil {
		return err
	}
	files, _, err := buildMetadata(ctx, rt, repos)
	if err != nil {
		return err
	}
	for _, file := range files {
		if file.path == p {
			if signed {
				data, ok, err := signer.SignDetachedASCII(ctx, req.Repository, file.raw)
				if err != nil {
					return err
				}
				if !ok {
					return domain.NotFound("RPM signature not found")
				}
				serveBytes(w, r, "application/pgp-signature", data)
				return nil
			}
			serveBytes(w, r, file.contentType, file.raw)
			return nil
		}
	}
	return domain.NotFound("RPM metadata not found")
}

func isGeneratedPath(p string) bool {
	for _, kind := range metadataKinds {
		if p == "repodata/"+kind+".xml.gz" || hashedMetadata(p) && strings.HasSuffix(p, "-"+kind+".xml.gz") {
			return true
		}
	}
	return false
}

func hashedMetadata(p string) bool {
	name := strings.TrimPrefix(p, "repodata/")
	value, _, ok := strings.Cut(name, "-")
	return ok && len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
}

func serveBytes(w http.ResponseWriter, r *http.Request, ct string, raw []byte) {
	w.Header().Set("Content-Type", ct)
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(raw)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(raw))
}

func proxyMetadata(ctx context.Context, rt spi.Runtime, repo domain.Repository, p string) ([]byte, error) {
	ct := metadataContentType(p)
	return spi.ReadProxyAsset(ctx, rt, repo, p, spi.ProxyCacheOptions{Mutable: true, ContentType: ct, MaxBytes: maxMetadata})
}

func metadataContentType(p string) string {
	switch {
	case strings.HasSuffix(p, ".gz"):
		return "application/gzip"
	case p == repomdPath+".asc":
		return "application/pgp-signature"
	case strings.HasSuffix(p, ".xml"):
		return "application/xml"
	default:
		return "application/octet-stream"
	}
}

func serveProxyMetadata(w http.ResponseWriter, r *http.Request, rt spi.Runtime, repo domain.Repository, p string) error {
	ctx := r.Context()
	download := func(p string) ([]byte, error) {
		return spi.ReadProxyDownload(ctx, rt, repo, p, spi.ProxyCacheOptions{Mutable: true, ContentType: metadataContentType(p), MaxBytes: maxMetadata})
	}
	raw, err := download(p)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		for _, kind := range metadataKinds {
			if p != "repodata/"+kind+".xml.gz" {
				continue
			}
			md, readErr := readRepoMD(ctx, rt, repo)
			if readErr != nil {
				return readErr
			}
			data, found := findData(md, kind)
			if found && strings.HasSuffix(data.Location.Href, ".xml.gz") && data.Location.Href != p {
				raw, err = download(data.Location.Href)
			}
		}
	}
	if err != nil {
		return err
	}
	serveBytes(w, r, metadataContentType(p), raw)
	return nil
}

func hostedRecords(ctx context.Context, rt spi.Runtime, repo domain.Repository) ([]packageRecord, error) {
	var records []packageRecord
	err := spi.WalkRepositoryAssets(ctx, rt, repo.ID, "packages/", func(a domain.Asset) error {
		if !strings.HasPrefix(a.Path, "packages/") || !validPath(a.Path) || path.Ext(a.Path) != ".rpm" {
			return nil
		}
		asset, body, err := rt.GetAsset(ctx, repo, a.Path)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		m, err := readRPM(body, a.Path)
		_ = body.Close()
		if err != nil {
			return err
		}
		mod := asset.UpdatedAt
		if mod.IsZero() {
			mod = asset.CreatedAt
		}
		ts := int64(0)
		if !mod.IsZero() {
			ts = max(0, mod.Unix())
		}
		p := primaryPackage{
			Type: "rpm", Name: m.Name, Arch: m.Arch, Version: m.evr(), Checksum: checksum{"sha256", "YES", asset.SHA256},
			Summary: m.Summary, Description: m.Description, Packager: m.Packager, URL: m.URL,
			Time: rpmTime{ts, m.BuildTime}, Size: rpmSize{asset.SizeBytes, m.InstalledSize, m.ArchiveSize}, Location: location{a.Path},
			Format: rpmFormat{License: m.License, Vendor: m.Vendor, Group: m.Group, BuildHost: m.BuildHost, SourceRPM: m.SourceRPM,
				HeaderRange: headerRange{m.HeaderStart, m.HeaderEnd}, Provides: m.Provides, Requires: m.Requires,
				Conflicts: m.Conflicts, Obsoletes: m.Obsoletes, Files: m.Files},
		}
		records = append(records, packageRecord{p, filelistPackage{p.ref(), m.Files}, otherPackage{p.ref(), m.Changelogs}})
		return nil
	})
	return records, err
}

func readRepoMD(ctx context.Context, rt spi.Runtime, repo domain.Repository) (repoMD, error) {
	var md repoMD
	raw, err := proxyMetadata(ctx, rt, repo, repomdPath)
	if err != nil {
		return md, err
	}
	if err := xml.Unmarshal(raw, &md); err != nil {
		return md, domain.UpstreamError("invalid upstream repomd.xml", err)
	}
	return md, nil
}

func findData(md repoMD, kind string) (repoData, bool) {
	for _, d := range md.Data {
		if d.Type == kind && validPath(d.Location.Href) &&
			strings.HasPrefix(d.Location.Href, "repodata/") && !strings.Contains(d.Location.Href, ":") {
			return d, true
		}
	}
	return repoData{}, false
}

func matchesChecksum(c checksum, raw []byte) bool {
	var got string
	switch c.Type {
	case "sha256":
		got = fmt.Sprintf("%x", sha256.Sum256(raw))
	case "sha512":
		got = fmt.Sprintf("%x", sha512.Sum512(raw))
	case "sha1", "sha":
		got = fmt.Sprintf("%x", sha1.Sum(raw))
	default:
		return false
	}
	return strings.EqualFold(c.Value, got)
}

func decodeProxyMetadata(ctx context.Context, rt spi.Runtime, repo domain.Repository, d repoData, out any) error {
	p := d.Location.Href
	raw, err := proxyMetadata(ctx, rt, repo, p)
	if err != nil {
		return err
	}
	if (d.Size != 0 && len(raw) != d.Size) || (d.Checksum.Value != "" && !matchesChecksum(d.Checksum, raw)) {
		return domain.UpstreamError("RPM metadata compressed checksum or size mismatch", nil)
	}
	var body io.Reader = bytes.NewReader(raw)
	switch {
	case strings.HasSuffix(p, ".gz"):
		gz, err := gzip.NewReader(body)
		if err != nil {
			return domain.UpstreamError("invalid upstream RPM gzip metadata", err)
		}
		defer gz.Close()
		body = gz
	case strings.HasSuffix(p, ".bz2"):
		body = bzip2.NewReader(body)
	case !strings.HasSuffix(p, ".xml"):
		return domain.UpstreamError("unsupported upstream RPM metadata compression for group merging", nil)
	}
	plain, err := io.ReadAll(io.LimitReader(body, maxMetadata+1))
	if err != nil || len(plain) > maxMetadata {
		return domain.UpstreamError("invalid or oversized upstream RPM metadata", err)
	}
	if (d.OpenSize != 0 && len(plain) != d.OpenSize) || (d.OpenChecksum.Value != "" && !matchesChecksum(d.OpenChecksum, plain)) {
		return domain.UpstreamError("RPM metadata open checksum or size mismatch", nil)
	}
	if err := xml.Unmarshal(plain, out); err != nil {
		return domain.UpstreamError("invalid upstream RPM XML metadata", err)
	}
	return nil
}

func proxyRecords(ctx context.Context, rt spi.Runtime, repo domain.Repository) ([]packageRecord, int64, error) {
	md, err := readRepoMD(ctx, rt, repo)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	main, ok := findData(md, "primary")
	if !ok {
		return nil, 0, domain.UpstreamError("missing upstream RPM primary metadata", nil)
	}
	var primary primaryDoc
	var files filelistsDoc
	var other otherDoc
	if err := decodeProxyMetadata(ctx, rt, repo, main, &primary); err != nil {
		return nil, 0, err
	}
	if data, ok := findData(md, "filelists"); ok {
		if err := decodeProxyMetadata(ctx, rt, repo, data, &files); err != nil {
			return nil, 0, err
		}
	}
	if data, ok := findData(md, "other"); ok {
		if err := decodeProxyMetadata(ctx, rt, repo, data, &other); err != nil {
			return nil, 0, err
		}
	}
	byFile, byOther := map[string]filelistPackage{}, map[string]otherPackage{}
	for _, p := range files.Packages {
		byFile[p.ID] = p
	}
	for _, p := range other.Packages {
		byOther[p.ID] = p
	}
	var out []packageRecord
	for _, p := range primary.Packages {
		p.Location.Href = strings.TrimPrefix(p.Location.Href, "./")
		if !validPath(p.Location.Href) || strings.Contains(p.Location.Href, "://") ||
			!strings.HasSuffix(p.Location.Href, ".rpm") || p.Checksum.Value == "" {
			continue
		}
		f, ok := byFile[p.Checksum.Value]
		if !ok {
			f = filelistPackage{p.ref(), p.Format.Files}
		}
		o, ok := byOther[p.Checksum.Value]
		if !ok {
			o = otherPackage{p.ref(), nil}
		}
		out = append(out, packageRecord{p, f, o})
	}
	return out, main.Timestamp, nil
}

func buildMetadata(ctx context.Context, rt spi.Runtime, repos []domain.Repository) ([]metadataFile, int64, error) {
	var timestamp int64
	records := map[[5]string]packageRecord{}
	paths := map[string]bool{}
	for _, repo := range repos {
		var list []packageRecord
		var err error
		switch repo.Type {
		case domain.RepoTypeHosted:
			list, err = hostedRecords(ctx, rt, repo)
		case domain.RepoTypeProxy:
			var upstreamStamp int64
			list, upstreamStamp, err = proxyRecords(ctx, rt, repo)
			timestamp = max(timestamp, upstreamStamp)
		}
		if err != nil {
			return nil, 0, err
		}
		for _, record := range list {
			key := packageKey(record.primary)
			p := record.primary.Location.Href
			if _, ok := records[key]; !ok && !paths[p] {
				records[key], paths[p] = record, true
				timestamp = max(timestamp, record.primary.Time.File)
			}
		}
	}
	keys := make([][5]string, 0, len(records))
	for key := range records {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b [5]string) int { return slices.Compare(a[:], b[:]) })
	primary := primaryDoc{NS: commonNS, RPMNS: rpmNS, Count: len(keys)}
	files := filelistsDoc{NS: filelistsNS, Count: len(keys)}
	other := otherDoc{NS: otherNS, Count: len(keys)}
	for _, key := range keys {
		record := records[key]
		primary.Packages = append(primary.Packages, record.primary)
		files.Packages = append(files.Packages, record.files)
		other.Packages = append(other.Packages, record.other)
	}
	result := make([]metadataFile, 0, 7)
	md := repoMD{NS: repoNS, Revision: strconv.FormatInt(timestamp, 10)}
	for _, item := range []struct {
		kind string
		doc  any
	}{
		{"primary", primary}, {"filelists", files}, {"other", other},
	} {
		raw, err := xml.Marshal(item.doc)
		if err != nil {
			return nil, 0, err
		}
		raw = append([]byte(xml.Header), raw...)
		var compressed bytes.Buffer
		gz := gzip.NewWriter(&compressed)
		_, _ = gz.Write(raw)
		_ = gz.Close()
		data := compressed.Bytes()
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		name := item.kind + ".xml.gz"
		unhashed, hashed := "repodata/"+name, "repodata/"+digest+"-"+name
		md.Data = append(md.Data, repoData{
			Type: item.kind, Checksum: checksum{Type: "sha256", Value: digest},
			OpenChecksum: checksum{Type: "sha256", Value: fmt.Sprintf("%x", sha256.Sum256(raw))},
			Location:     location{hashed}, Timestamp: timestamp, Size: len(data), OpenSize: len(raw),
		})
		result = append(result, metadataFile{unhashed, "application/gzip", data}, metadataFile{hashed, "application/gzip", data})
	}
	raw, err := xml.Marshal(md)
	if err != nil {
		return nil, 0, err
	}
	result = append(result, metadataFile{repomdPath, "application/xml", append([]byte(xml.Header), raw...)})
	return result, int64(len(records)), nil
}

func (*Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	if repo.Type != domain.RepoTypeHosted {
		return spi.ReindexResult{}, domain.InvalidState("RPM reindex requires a hosted repository")
	}
	files, count, err := buildMetadata(ctx, rt, []domain.Repository{repo})
	result := spi.ReindexResult{ArtifactsIndexed: count}
	if err != nil {
		return result, err
	}
	for _, f := range files {
		_, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: f.path, ContentType: f.contentType, Body: bytes.NewReader(f.raw)})
		if err != nil {
			return result, err
		}
		result.MetadataUpdated++
	}
	return result, nil
}
