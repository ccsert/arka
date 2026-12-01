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

func (d *Driver) serveMetadata(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, depth int) error {
	prefix, p, ok := splitMetadataPath(req.RelPath)
	ctx := r.Context()
	signer, _ := rt.(spi.MetadataSigner)
	if req.RelPath == "RPM-GPG-KEY" || ok && strings.Count(prefix, "/") == depth && p == repomdPath+".key" {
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
	if !ok {
		return domain.NotFound("RPM resource not found")
	}
	ctx, req, err := spi.BeginMetadataCatalog(ctx, rt, req)
	if err != nil {
		return err
	}
	r = r.WithContext(ctx)
	cfg, err := readConfig(req.Repository.FormatConfig)
	if err != nil {
		return err
	}
	if strings.Count(prefix, "/") != cfg.RepodataDepth {
		return domain.NotFound("RPM resource not found")
	}
	members, err := spi.MetadataMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	if req.Repository.Type == domain.RepoTypeProxy {
		if !members[0].Full {
			return domain.Forbidden("unscoped read required for upstream RPM metadata")
		}
		return d.serveProxyMetadata(w, r, rt, members[0], prefix, p)
	}
	var publicKey []byte
	signed := p == repomdPath+".asc"
	if signed {
		if signer == nil {
			return domain.NotFound("RPM signature not found")
		}
		var ok bool
		publicKey, ok, err = signer.PublicKeyArmored(ctx, req.Repository)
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
	sources, key, err := d.metadataSources(ctx, rt, req.Repository, members, prefix)
	if err != nil {
		return err
	}
	media := metadataContentType(p)
	if req.Repository.Type == domain.RepoTypeHosted {
		// Historical checksum URLs remain valid for whole-repository readers.
		if members[0].Full && hashedMetadata(p) {
			if err := spi.CheckMetadataCatalog(ctx); err != nil {
				return err
			}
			err := spi.ServeAsset(w, r, rt, req.Repository, prefix+p, spi.ServeAssetOptions{ContentTypeOverride: media, CacheControl: "private, no-cache"})
			if !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
		}
		a, ok, err := spi.ReindexedAsset(ctx, rt, req.Repository, prefix+p, key)
		if err != nil {
			return err
		}
		if ok {
			if !signed {
				if err := spi.CheckMetadataCatalog(ctx); err != nil {
					return err
				}
				return d.cache.ServeStored(w, r, rt, req.Repository, a, media, 0)
			}
			return d.serveSignature(w, r, req, signer, key, publicKey, func() ([]byte, error) { return spi.ReadMetadataInput(ctx, rt, req.Repository, a, 0) })
		}
	}
	generation, err := d.generations.Get(ctx, key, func() (metadataGeneration, int, error) {
		files, _, err := buildMetadata(ctx, rt, sources)
		gen := make(metadataGeneration, len(files))
		size := 0
		for _, f := range files {
			gen[f.path] = spi.NewMetadataFile(f.raw)
			size += len(f.raw)
		}
		return gen, size, err
	})
	if err != nil {
		return err
	}
	file, ok := generation[p]
	if !ok {
		return domain.NotFound("RPM metadata not found")
	}
	if signed {
		return d.serveSignature(w, r, req, signer, key, publicKey, func() ([]byte, error) { return file.Data, nil })
	}
	if err := spi.CheckMetadataCatalog(ctx); err != nil {
		return err
	}
	file.Serve(w, r, media)
	return nil
}

func (d *Driver) serveSignature(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, signer spi.MetadataSigner, key string, publicKey []byte, read func() ([]byte, error)) error {
	rev := spi.NewMetadataRevision(req.Repository, req.RelPath)
	rev.Add(key, string(publicKey))
	file, err := d.cache.File(r.Context(), rev.Key(), func() ([]byte, error) {
		raw, err := read()
		if err != nil {
			return nil, err
		}
		signature, ok, err := signer.SignDetachedASCII(r.Context(), req.Repository, raw)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, domain.NotFound("RPM signature not found")
		}
		return signature, spi.CheckMetadataSigningKey(r.Context(), signer, req.Repository, publicKey)
	})
	if err == nil {
		err = spi.CheckMetadataCatalog(r.Context())
	}
	if err == nil {
		file.Serve(w, r, "application/pgp-signature")
	}
	return err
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

func metadataContentType(p string) string {
	switch {
	case strings.HasSuffix(p, ".gz"):
		return "application/gzip"
	case strings.HasSuffix(p, "/repomd.xml.asc"):
		return "application/pgp-signature"
	case strings.HasSuffix(p, ".xml"):
		return "application/xml"
	default:
		return "application/octet-stream"
	}
}

func (d *Driver) serveProxyMetadata(w http.ResponseWriter, r *http.Request, rt spi.Runtime, m spi.MetadataMember, prefix, p string) error {
	ctx := r.Context()
	asset, err := lookupRPM(ctx, rt, m, prefix+p)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		for _, kind := range metadataKinds {
			if p != "repodata/"+kind+".xml.gz" {
				continue
			}
			md, _, err := d.proxyManifest(ctx, rt, m, prefix)
			if err != nil {
				return err
			}
			dep, ok := findData(md, kind)
			if ok && strings.HasSuffix(dep.Location.Href, ".xml.gz") && dep.Location.Href != p {
				return d.serveProxyFile(w, r, rt, m, prefix+dep.Location.Href)
			}
		}
	}
	if err != nil {
		return err
	}
	return d.writeProxyFile(w, r, rt, m.Repository, asset)
}
func (d *Driver) serveProxyFile(w http.ResponseWriter, r *http.Request, rt spi.Runtime, m spi.MetadataMember, p string) error {
	a, err := lookupRPM(r.Context(), rt, m, p)
	if err != nil {
		return err
	}
	return d.writeProxyFile(w, r, rt, m.Repository, a)
}
func (d *Driver) writeProxyFile(w http.ResponseWriter, r *http.Request, rt spi.Runtime, repo domain.Repository, a domain.Asset) error {
	if err := spi.CheckMetadataCatalog(r.Context()); err != nil {
		return err
	}
	return d.cache.ServeStored(w, r, rt, repo, a, metadataContentType(a.Path), maxMetadata)
}
func lookupRPM(ctx context.Context, rt spi.Runtime, m spi.MetadataMember, p string) (domain.Asset, error) {
	return m.Lookup(ctx, rt, p, spi.ProxyCacheOptions{Mutable: true, ContentType: metadataContentType(p), MaxBytes: maxMetadata})
}
func hostedRecords(ctx context.Context, rt spi.Runtime, repo domain.Repository, assets []domain.Asset, prefix string) ([]packageRecord, error) {
	var records []packageRecord
	for _, asset := range assets {
		body, err := spi.OpenCatalogInput(ctx, rt, repo, asset)
		if err != nil {
			return nil, err
		}
		m, err := readRPM(body, asset.Path)
		_ = body.Close()
		if err != nil {
			return nil, err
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
			Time: rpmTime{ts, m.BuildTime}, Size: rpmSize{asset.SizeBytes, m.InstalledSize, m.ArchiveSize}, Location: location{strings.TrimPrefix(asset.Path, prefix)},
			Format: rpmFormat{License: m.License, Vendor: m.Vendor, Group: m.Group, BuildHost: m.BuildHost, SourceRPM: m.SourceRPM,
				HeaderRange: headerRange{m.HeaderStart, m.HeaderEnd}, Provides: m.Provides, Requires: m.Requires,
				Conflicts: m.Conflicts, Obsoletes: m.Obsoletes, Files: m.Files},
		}
		records = append(records, packageRecord{p, filelistPackage{p.ref(), m.Files}, otherPackage{p.ref(), m.Changelogs}})
	}
	return records, nil
}

func (d *Driver) proxyManifest(ctx context.Context, rt spi.Runtime, m spi.MetadataMember, prefix string) (repoMD, domain.Asset, error) {
	a, err := lookupRPM(ctx, rt, m, prefix+repomdPath)
	if err != nil {
		return repoMD{}, a, err
	}
	rev := spi.NewMetadataRevision(m.Repository, prefix+repomdPath)
	rev.Asset(a)
	md, err := d.manifests.Get(ctx, rev.Key(), func() (repoMD, int, error) {
		raw, err := spi.ReadMetadataInput(ctx, rt, m.Repository, a, maxMetadata)
		if err != nil {
			return repoMD{}, 0, err
		}
		var md repoMD
		if err := xml.Unmarshal(raw, &md); err != nil {
			return md, 0, domain.UpstreamError("invalid upstream repomd.xml", err)
		}
		return md, len(raw), nil
	})
	return md, a, err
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

func decodeProxyMetadata(ctx context.Context, rt spi.Runtime, src rpmSource, d repoData, out any) error {
	p := d.Location.Href
	raw, err := spi.ReadMetadataInput(ctx, rt, src.repo, src.dependencies[p], maxMetadata)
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

func proxyRecords(ctx context.Context, rt spi.Runtime, src rpmSource) ([]packageRecord, int64, error) {
	md := src.md
	main, ok := findData(md, "primary")
	if !ok {
		return nil, 0, domain.UpstreamError("missing upstream RPM primary metadata", nil)
	}
	var primary primaryDoc
	var files filelistsDoc
	var other otherDoc
	if err := decodeProxyMetadata(ctx, rt, src, main, &primary); err != nil {
		return nil, 0, err
	}
	if data, ok := findData(md, "filelists"); ok {
		if err := decodeProxyMetadata(ctx, rt, src, data, &files); err != nil {
			return nil, 0, err
		}
	}
	if data, ok := findData(md, "other"); ok {
		if err := decodeProxyMetadata(ctx, rt, src, data, &other); err != nil {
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

type metadataGeneration map[string]spi.MetadataFile
type rpmSource struct {
	repo         domain.Repository
	packages     []domain.Asset
	prefix       string
	md           repoMD
	dependencies map[string]domain.Asset
}

func (d *Driver) metadataSources(ctx context.Context, rt spi.Runtime, repo domain.Repository, members []spi.MetadataMember, prefix string) ([]rpmSource, string, error) {
	rev := spi.NewMetadataRevision(repo, "rpm-generation-v1")
	if prefix != "" {
		rev.Add(prefix)
	}
	var sources []rpmSource
	for _, m := range members {
		rev.Repository(m.Repository)
		src := rpmSource{repo: m.Repository, prefix: prefix}
		switch m.Repository.Type {
		case domain.RepoTypeHosted:
			inventory := prefix
			if inventory == "" {
				inventory = "packages/"
			}
			a, err := m.CatalogInventory(ctx, rt, rev, inventory, "rpm-archives", rpmAssetPath)
			if err != nil {
				return nil, "", err
			}
			src.packages = a
		case domain.RepoTypeProxy:
			if !m.Full {
				continue
			}
			md, a, err := d.proxyManifest(ctx, rt, m, prefix)
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil {
				return nil, "", err
			}
			rev.Asset(a)
			src.md = md
			src.dependencies = make(map[string]domain.Asset)
			for _, kind := range metadataKinds {
				if dep, ok := findData(md, kind); ok {
					a, err := lookupRPM(ctx, rt, m, prefix+dep.Location.Href)
					if err != nil {
						return nil, "", err
					}
					rev.Asset(a)
					src.dependencies[dep.Location.Href] = a
				}
			}
		default:
			continue
		}
		sources = append(sources, src)
	}
	return sources, rev.Key(), nil
}

func buildMetadata(ctx context.Context, rt spi.Runtime, sources []rpmSource) ([]metadataFile, int64, error) {
	var timestamp int64
	records := map[[5]string]packageRecord{}
	paths := map[string]bool{}
	for _, src := range sources {
		var list []packageRecord
		var err error
		switch src.repo.Type {
		case domain.RepoTypeHosted:
			list, err = hostedRecords(ctx, rt, src.repo, src.packages, src.prefix)
		case domain.RepoTypeProxy:
			var upstreamStamp int64
			list, upstreamStamp, err = proxyRecords(ctx, rt, src)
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

func (d *Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	if repo.Type != domain.RepoTypeHosted {
		return spi.ReindexResult{}, domain.InvalidState("RPM reindex requires a hosted repository")
	}
	cfg, err := readConfig(repo.FormatConfig)
	if err != nil {
		return spi.ReindexResult{}, err
	}
	member := spi.MaintenanceMetadataMember(repo)
	prefixes, err := metadataPrefixes(ctx, rt, member, cfg.RepodataDepth)
	var result spi.ReindexResult
	if err != nil {
		return result, err
	}
	for _, prefix := range prefixes {
		sources, key, err := d.metadataSources(ctx, rt, repo, []spi.MetadataMember{member}, prefix)
		if err != nil {
			return result, err
		}
		files, count, err := buildMetadata(ctx, rt, sources)
		if err != nil {
			return result, err
		}
		result.ArtifactsIndexed += count
		for _, f := range files {
			_, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: prefix + f.path, UpstreamETag: key, ContentType: f.contentType, Body: bytes.NewReader(f.raw)})
			if err != nil {
				return result, err
			}
			result.MetadataUpdated++
		}
	}
	return result, nil
}
