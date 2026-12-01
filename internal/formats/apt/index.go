package apt

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const maxIndex = 32 << 20

type indexTarget struct {
	component string
	arch      string
}

func (t indexTarget) path() string { return t.component + "/binary-" + t.arch + "/Packages" }

type indexFile struct {
	name, contentType string
	data              []byte
}

func (d *Driver) serveIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) error {
	signer, _ := rt.(spi.MetadataSigner)
	if req.RelPath == "key.gpg" || req.RelPath == "public.gpg" {
		if signer == nil {
			return domain.NotFound("APT signing key not found")
		}
		data, ok, err := signer.PublicKeyArmored(r.Context(), req.Repository)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("APT signing key not found")
		}
		serveIndexBytes(w, r, "application/pgp-keys", data)
		return nil
	}
	parts := strings.Split(req.RelPath, "/")
	if len(parts) < 3 || parts[0] != "dists" || !slug.MatchString(parts[1]) {
		return domain.NotFound("APT resource not found")
	}
	ctx, req, err := spi.BeginMetadataCatalog(r.Context(), rt, req)
	if err != nil {
		return err
	}
	r = r.WithContext(ctx)
	if req.Repository.Type == domain.RepoTypeProxy {
		members, err := spi.MetadataMembers(ctx, rt, req)
		if err != nil {
			return err
		}
		if !members[0].Full {
			return domain.Forbidden("unscoped read required for upstream APT metadata")
		}
		// A signed upstream Release may advertise xz indices, translations, and by-hash paths.
		ct := "application/octet-stream"
		switch {
		case strings.HasSuffix(req.RelPath, ".gz"):
			ct = "application/gzip"
		case strings.HasSuffix(req.RelPath, ".xz"):
			ct = "application/x-xz"
		case strings.HasSuffix(req.RelPath, ".gpg"):
			ct = "application/pgp-signature"
		case parts[len(parts)-1] == "Packages" || parts[len(parts)-1] == "Release" || parts[len(parts)-1] == "InRelease":
			ct = "text/plain; charset=utf-8"
		}
		a, err := members[0].Lookup(r.Context(), rt, req.RelPath, spi.ProxyCacheOptions{Mutable: true, ContentType: ct, MaxBytes: maxIndex})
		if err != nil {
			return err
		}
		return d.cache.ServeStored(w, r, rt, req.Repository, a, ct, maxIndex)
	}
	signedRelease := len(parts) == 3 && (parts[2] == "InRelease" || parts[2] == "Release.gpg")
	cfg, err := readConfig(req.Repository.FormatConfig)
	if err != nil {
		return err
	}
	automatic := len(parts) == 3 && (parts[2] == "Release" || signedRelease) && cfg.SignatureRefreshSeconds > 0
	var publicKey []byte
	if signedRelease || automatic {
		if signer == nil {
			return domain.NotFound("APT signature not found")
		}
		var ok bool
		publicKey, ok, err = signer.PublicKeyArmored(r.Context(), req.Repository)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("APT signature not found")
		}
	}
	isRelease := len(parts) == 3 && (parts[2] == "Release" || signedRelease)
	isPackages := len(parts) == 5 && slug.MatchString(parts[2]) && strings.HasPrefix(parts[3], "binary-") &&
		slug.MatchString(strings.TrimPrefix(parts[3], "binary-")) && (parts[4] == "Packages" || parts[4] == "Packages.gz")
	if !isRelease && !isPackages {
		return domain.NotFound("APT resource not found")
	}
	ct := "text/plain; charset=utf-8"
	if strings.HasSuffix(req.RelPath, ".gz") {
		ct = "application/gzip"
	}
	if len(cfg.Distributions) > 0 && !contains(cfg.Distributions, parts[1]) {
		return domain.NotFound("APT distribution not found")
	}
	now := d.now().UTC()
	signing := indexSigning{signer: signer, publicKey: publicKey}
	if automatic {
		signing.window = cfg.signatureWindow(now)
	}
	build := func(ctx context.Context) (preparedIndex, error) {
		return d.prepareIndex(ctx, rt, req, parts, cfg, signing)
	}
	var index preparedIndex
	key := spi.NewMetadataRevision(req.Repository, "apt-group-release")
	key.Add(req.RelPath, string(publicKey), signing.window.date.Format(time.RFC3339))
	if cacheKey, deadline, cacheable := spi.MetadataCatalogCacheKey(ctx, key); cacheable && isRelease && req.Repository.Type == domain.RepoTypeGroup {
		if automatic && (deadline.IsZero() || signing.window.refresh.Before(deadline)) {
			deadline = signing.window.refresh
		}
		index, err = d.groupReleases.GetExpiring(ctx, cacheKey, func() (preparedIndex, int, time.Time, error) {
			tracked, expires := spi.TrackMetadataProxyFreshness(ctx, deadline)
			result, err := build(tracked)
			return result, result.size(), expires(), err
		})
	} else {
		index, err = build(ctx)
	}
	if err != nil {
		return err
	}
	if err := spi.CheckMetadataCatalog(ctx); err != nil {
		return err
	}
	if parts[2] == "Release.gpg" {
		ct = "application/pgp-signature"
	}
	if index.bundle != nil {
		index.bundle.serve(w, r, parts[2], ct, signing.window, now)
	} else {
		index.file.Serve(w, r, ct)
	}
	return nil
}

type indexSigning struct {
	signer    spi.MetadataSigner
	publicKey []byte
	window    signatureWindow
}

type preparedIndex struct {
	file   spi.MetadataFile
	bundle *releaseBundle
}

func (p preparedIndex) size() int {
	if p.bundle != nil {
		return len(p.bundle.release.Data) + len(p.bundle.clear.Data) + len(p.bundle.detached.Data)
	}
	return len(p.file.Data)
}

func (d *Driver) prepareIndex(ctx context.Context, rt spi.Runtime, req spi.ProtocolRequest, parts []string, cfg config, signing indexSigning) (preparedIndex, error) {
	members, err := spi.MetadataMembers(ctx, rt, req)
	if err != nil {
		return preparedIndex{}, err
	}
	isPackages := len(parts) == 5
	signedRelease := parts[2] == "InRelease" || parts[2] == "Release.gpg"
	window := signing.window
	automatic := !window.date.IsZero()
	logical := req.RelPath
	if automatic {
		logical = "dists/" + parts[1] + "/signed-release"
	}
	rev := spi.NewMetadataRevision(req.Repository, logical)
	rev.Add(string(signing.publicKey))
	if automatic {
		rev.Add(window.date.Format(time.RFC3339))
	}
	sources, hasProxy, err := d.sources(ctx, rt, members, rev, parts[1], !isPackages)
	if err != nil {
		return preparedIndex{}, err
	}
	var parsed *catalog
	catalogFor := func() (catalog, error) {
		if parsed != nil {
			return *parsed, nil
		}
		c, err := d.collectCatalog(ctx, rt, sources)
		if err == nil {
			parsed = &c
		}
		return c, err
	}
	var targets []indexTarget
	if isPackages {
		targets = []indexTarget{{parts[2], strings.TrimPrefix(parts[3], "binary-")}}
	} else if hasProxy {
		// Discover upstream package paths once for this combination of local
		// archives and upstream Release documents, before checking their digests.
		axes, err := d.axes.Get(ctx, rev.Key(), func() (releaseAxes, int, error) {
			c, err := catalogFor()
			if err != nil {
				return releaseAxes{}, 0, err
			}
			axes := c.axes(cfg)
			size := 0
			for _, s := range axes.comps {
				size += len(s) + 16
			}
			for _, s := range axes.arches {
				size += len(s) + 16
			}
			return axes, size, nil
		})
		if err != nil {
			return preparedIndex{}, err
		}
		for _, comp := range axes.comps {
			for _, arch := range axes.arches {
				targets = append(targets, indexTarget{comp, arch})
			}
		}
	}
	for i := range sources {
		src := &sources[i]
		if src.repo.Type != domain.RepoTypeProxy {
			continue
		}
		for _, target := range targets {
			p := "dists/" + parts[1] + "/" + target.path()
			probeCtx, probeFresh := spi.TrackMetadataProxyFreshness(ctx, time.Time{})
			a, err := aptLookup(probeCtx, rt, src.member, p, "text/plain")
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				gzCtx, gzFresh := spi.TrackMetadataProxyFreshness(ctx, time.Time{})
				a, err = aptLookup(gzCtx, rt, src.member, p+".gz", "application/gzip")
				if err == nil {
					spi.RecordMetadataProxyFreshness(ctx, gzFresh())
				} else {
					spi.RecordMetadataProxyFreshness(ctx, probeFresh())
					spi.RecordMetadataProxyFreshness(ctx, gzFresh())
				}
			} else {
				spi.RecordMetadataProxyFreshness(ctx, probeFresh())
			}
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil {
				return preparedIndex{}, err
			}
			rev.Asset(a)
			src.indices[target] = a
		}
	}
	if automatic {
		bundle, err := d.releases.Get(ctx, rev.Key(), func() (releaseBundle, int, error) {
			c, err := catalogFor()
			if err != nil {
				return releaseBundle{}, 0, err
			}
			_, data, err := c.release(ctx, rt, cfg, parts[1], window)
			if err != nil {
				return releaseBundle{}, 0, err
			}
			result, err := d.signRelease(ctx, signing.signer, req.Repository, signing.publicKey, data)
			return result, len(result.release.Data) + len(result.clear.Data) + len(result.detached.Data), err
		})
		if err != nil {
			return preparedIndex{}, err
		}
		return preparedIndex{bundle: &bundle}, nil
	}
	file, err := d.cache.File(ctx, rev.Key(), func() ([]byte, error) {
		c, err := catalogFor()
		if err != nil {
			return nil, err
		}
		if isPackages {
			data, err := c.packages(ctx, rt, targets[0])
			if err == nil && parts[4] == "Packages.gz" {
				data = gzipBytes(data)
			}
			return data, err
		}
		_, data, err := c.release(ctx, rt, cfg, parts[1], signatureWindow{})
		if err != nil || !signedRelease {
			return data, err
		}
		var ok bool
		if parts[2] == "InRelease" {
			data, ok, err = signing.signer.SignClearsign(ctx, req.Repository, data)
		} else {
			data, ok, err = signing.signer.SignDetachedASCII(ctx, req.Repository, data)
		}
		if err == nil && !ok {
			return nil, domain.NotFound("APT signature not found")
		}
		if err != nil {
			return nil, err
		}
		return data, spi.CheckMetadataSigningKey(ctx, signing.signer, req.Repository, signing.publicKey)
	})
	return preparedIndex{file: file}, err
}

func serveIndexBytes(w http.ResponseWriter, r *http.Request, ct string, data []byte) {
	w.Header().Set("Content-Type", ct)
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func gzipBytes(data []byte) []byte {
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	_, _ = z.Write(data)
	_ = z.Close()
	return out.Bytes()
}

type catalogMember struct {
	repo     domain.Repository
	packages []control
	release  control
	indices  map[indexTarget]domain.Asset
}

type catalog struct {
	members []catalogMember
	updated time.Time
	count   int64
}

type aptSource struct {
	catalogMember
	member   spi.MetadataMember
	archives []domain.Asset
}

func aptLookup(ctx context.Context, rt spi.Runtime, m spi.MetadataMember, path, media string) (domain.Asset, error) {
	return m.Lookup(ctx, rt, path, spi.ProxyCacheOptions{Mutable: true, ContentType: media, MaxBytes: maxIndex})
}
func (d *Driver) sources(ctx context.Context, rt spi.Runtime, members []spi.MetadataMember, rev *spi.MetadataRevision, dist string, inventory bool) ([]aptSource, bool, error) {
	var sources []aptSource
	hasProxy := false
	for _, m := range members {
		rev.Repository(m.Repository)
		src := aptSource{member: m, catalogMember: catalogMember{repo: m.Repository}}
		switch m.Repository.Type {
		case domain.RepoTypeHosted:
			assets, err := m.CatalogInventory(ctx, rt, rev, "pool/", "deb-archives", func(p string) bool { return validPath(p) && strings.HasSuffix(p, ".deb") })
			if err != nil {
				return nil, false, err
			}
			src.archives = assets
		case domain.RepoTypeProxy:
			if !m.Full {
				continue
			}
			hasProxy = true
			src.indices = make(map[indexTarget]domain.Asset)
			if inventory {
				prefix := "dists/" + dist + "/"
				a, err := aptLookup(ctx, rt, m, prefix+"Release", "text/plain")
				if domain.IsCode(err, domain.ErrCodeNotFound) {
					a, err = aptLookup(ctx, rt, m, prefix+"InRelease", "text/plain")
				}
				if err == nil {
					rev.Asset(a)
					sub := spi.NewMetadataRevision(m.Repository, "apt-release-fields")
					sub.Asset(a)
					src.release, err = d.controls.Get(ctx, sub.Key(), func() (control, int, error) {
						raw, err := spi.ReadMetadataInput(ctx, rt, m.Repository, a, maxIndex)
						if err != nil {
							return nil, 0, err
						}
						if bytes.HasPrefix(raw, []byte("-----BEGIN PGP SIGNED MESSAGE-----")) {
							_, body, _ := bytes.Cut(raw, []byte("\n\n"))
							raw, _, _ = bytes.Cut(body, []byte("\n-----BEGIN PGP SIGNATURE-----"))
						}
						if stanzas := parseControl(raw); len(stanzas) > 0 {
							return stanzas[0], len(raw), nil
						}
						return nil, 0, nil
					})
				}
				if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
					return nil, false, err
				}
			}
		default:
			continue
		}
		sources = append(sources, src)
	}
	return sources, hasProxy, nil
}
func (d *Driver) collectCatalog(ctx context.Context, rt spi.Runtime, sources []aptSource) (catalog, error) {
	var out catalog
	for _, src := range sources {
		member := src.catalogMember
		for _, a := range src.archives {
			key := spi.NewMetadataRevision(src.repo, "deb-control")
			key.Asset(a)
			c, err := d.controls.Get(ctx, key.Key(), func() (control, int, error) {
				body, err := spi.OpenCatalogInput(ctx, rt, src.repo, a)
				if err != nil {
					return nil, 0, err
				}
				defer body.Close()
				c, err := readDeb(body, a.Path)
				if err != nil {
					return nil, 0, err
				}
				c["filename"] = a.Path
				c["size"] = strconv.FormatInt(a.SizeBytes, 10)
				c["md5sum"], c["sha1"], c["sha256"] = a.MD5, a.SHA1, a.SHA256
				size := 0
				for k, v := range c {
					size += len(k) + len(v) + 32
				}
				return c, size, nil
			})
			if err != nil {
				return out, err
			}
			member.packages = append(member.packages, c)
			out.count++
			out.updated = maxTime(out.updated, a.UpdatedAt)
		}
		if date, err := time.Parse(time.RFC1123, member.release["date"]); err == nil {
			out.updated = maxTime(out.updated, date)
		}
		out.members = append(out.members, member)
	}
	return out, nil
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func proxyPackages(ctx context.Context, rt spi.Runtime, repo domain.Repository, a domain.Asset) ([]control, error) {
	if a.Path == "" {
		return nil, nil
	}
	raw, err := spi.ReadMetadataInput(ctx, rt, repo, a, maxIndex)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(a.Path, ".gz") {
		return parseControl(raw), nil
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, domain.UpstreamError("invalid upstream APT gzip", err)
	}
	defer z.Close()
	data, err := io.ReadAll(io.LimitReader(z, maxIndex+1))
	if err != nil || len(data) > maxIndex {
		return nil, domain.UpstreamError("invalid or oversized upstream APT index", err)
	}
	return parseControl(data), nil
}

func (c catalog) packages(ctx context.Context, rt spi.Runtime, target indexTarget) ([]byte, error) {
	byID, paths := map[[3]string]control{}, map[string]bool{}
	for _, member := range c.members {
		list := member.packages
		if member.repo.Type == domain.RepoTypeProxy {
			var err error
			list, err = proxyPackages(ctx, rt, member.repo, member.indices[target])
			if err != nil {
				return nil, err
			}
		}
		for _, p := range list {
			filename := strings.TrimPrefix(p["filename"], "./")
			if !p.valid() || !validPath(filename) || !strings.HasSuffix(filename, ".deb") ||
				(p["architecture"] != target.arch && p["architecture"] != "all") {
				continue
			}
			if member.repo.Type == domain.RepoTypeHosted && poolComponent(filename) != target.component {
				continue
			}
			id := [3]string{p["package"], p["version"], p["architecture"]}
			if byID[id] == nil && !paths[filename] {
				if p["filename"] != filename {
					p = maps.Clone(p)
					p["filename"] = filename
				}
				byID[id], paths[filename] = p, true
			}
		}
	}
	order := make([][3]string, 0, len(byID))
	for id := range byID {
		order = append(order, id)
	}
	sort.Slice(order, func(i, j int) bool {
		for k := range order[i] {
			if order[i][k] != order[j][k] {
				return order[i][k] < order[j][k]
			}
		}
		return false
	})
	var out bytes.Buffer
	for _, id := range order {
		writeStanza(&out, byID[id])
	}
	return out.Bytes(), nil
}

func writeStanza(out *bytes.Buffer, c control) {
	first := []string{"Package", "Version", "Architecture", "Filename", "Size", "MD5sum", "SHA1", "SHA256",
		"SHA512", "Section", "Priority", "Maintainer", "Depends", "Installed-Size", "Homepage", "Description"}
	used := make(map[string]bool, len(first))
	for _, name := range first {
		key := strings.ToLower(name)
		if value := c[key]; value != "" {
			fmt.Fprintf(out, "%s: %s\n", name, value)
		}
		used[key] = true
	}
	var extra []string
	for name := range c {
		if !used[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	for _, name := range extra {
		fmt.Fprintf(out, "%s: %s\n", name, c[name])
	}
	out.WriteByte('\n')
}

type releaseAxes struct{ comps, arches []string }

func (c catalog) axes(cfg config) releaseAxes {
	components, architectures := map[string]bool{}, map[string]bool{}
	add := func(set map[string]bool, values []string) {
		for _, v := range values {
			if slug.MatchString(v) {
				set[v] = true
			}
		}
	}
	add(components, cfg.Components)
	add(architectures, cfg.Architectures)
	for _, member := range c.members {
		add(components, strings.Fields(member.release["components"]))
		add(architectures, strings.Fields(member.release["architectures"]))
		for _, p := range member.packages {
			components[poolComponent(p["filename"])] = true
			// Architecture-independent packages are included in every advertised index.
			if p["architecture"] != "all" {
				architectures[p["architecture"]] = true
			}
		}
	}
	if len(components) == 0 {
		components["main"] = true
	}
	if len(architectures) == 0 {
		architectures["amd64"] = true
	}
	return releaseAxes{sortedKeys(components), sortedKeys(architectures)}
}
func (c catalog) release(ctx context.Context, rt spi.Runtime, cfg config, dist string, window signatureWindow) ([]indexFile, []byte, error) {
	axes := c.axes(cfg)
	comps, arches := axes.comps, axes.arches
	var files []indexFile
	for _, comp := range comps {
		for _, arch := range arches {
			target := indexTarget{comp, arch}
			raw, err := c.packages(ctx, rt, target)
			if err != nil {
				return nil, nil, err
			}
			files = append(files, indexFile{target.path(), "text/plain; charset=utf-8", raw},
				indexFile{target.path() + ".gz", "application/gzip", gzipBytes(raw)})
		}
	}
	date := c.updated
	if !window.date.IsZero() {
		date = window.date
	}
	if date.IsZero() {
		date = time.Unix(0, 0)
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "Origin: Arka\nLabel: Arka\nSuite: %s\nCodename: %s\nDate: %s\nArchitectures: %s\nComponents: %s\n",
		dist, dist, date.UTC().Format(http.TimeFormat), strings.Join(arches, " "), strings.Join(comps, " "))
	if !window.expiry.IsZero() {
		fmt.Fprintf(&out, "Valid-Until: %s\n", window.expiry.Format(http.TimeFormat))
	}
	for _, section := range []struct {
		name string
		sum  func([]byte) string
	}{
		{"MD5Sum", func(b []byte) string { return fmt.Sprintf("%x", md5.Sum(b)) }},
		{"SHA1", func(b []byte) string { return fmt.Sprintf("%x", sha1.Sum(b)) }},
		{"SHA256", func(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }},
	} {
		fmt.Fprintf(&out, "%s:\n", section.name)
		for _, file := range files {
			fmt.Fprintf(&out, " %s %d %s\n", section.sum(file.data), len(file.data), file.name)
		}
	}
	return files, out.Bytes(), nil
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func (d *Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	if repo.Type != domain.RepoTypeHosted {
		return spi.ReindexResult{}, domain.InvalidState("APT reindex requires a hosted repository")
	}
	cfg, err := readConfig(repo.FormatConfig)
	if err != nil {
		return spi.ReindexResult{}, err
	}
	if len(cfg.Distributions) == 0 {
		cfg.Distributions = []string{"stable"}
	}
	sources, _, err := d.sources(ctx, rt, []spi.MetadataMember{spi.MaintenanceMetadataMember(repo)}, spi.NewMetadataRevision(repo, "apt-reindex"), "", false)
	if err != nil {
		return spi.ReindexResult{}, err
	}
	catalog, err := d.collectCatalog(ctx, rt, sources)
	if err != nil {
		return spi.ReindexResult{}, err
	}
	result := spi.ReindexResult{ArtifactsIndexed: catalog.count}
	window := cfg.signatureWindow(d.now().UTC())
	var signer spi.MetadataSigner
	var key []byte
	if !window.date.IsZero() {
		signer, _ = rt.(spi.MetadataSigner)
		if signer == nil {
			return result, domain.InvalidState("APT auto-refresh requires a repository PGP signing key")
		}
		var ok bool
		key, ok, err = signer.PublicKeyArmored(ctx, repo)
		if err != nil {
			return result, err
		}
		if !ok {
			return result, domain.InvalidState("APT auto-refresh requires a repository PGP signing key")
		}
	}
	seen := map[string]bool{}
	for _, dist := range cfg.Distributions {
		if seen[dist] {
			continue
		}
		seen[dist] = true
		files, release, err := catalog.release(ctx, rt, cfg, dist, window)
		if err != nil {
			return result, err
		}
		files = append(files, indexFile{"Release", "text/plain; charset=utf-8", release})
		if signer != nil {
			signed, err := d.signRelease(ctx, signer, repo, key, release)
			if err != nil {
				return result, err
			}
			files = append(files, indexFile{"InRelease", "text/plain; charset=utf-8", signed.clear.Data}, indexFile{"Release.gpg", "application/pgp-signature", signed.detached.Data})
			result.Detail = fmt.Sprintf("APT signed at %s. Valid until %s.", signed.signedAt.Format(time.RFC3339), window.expiry.Format(time.RFC3339))
		}
		for _, file := range files {
			_, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: "dists/" + dist + "/" + file.name,
				ContentType: file.contentType, Body: bytes.NewReader(file.data)})
			if err != nil {
				return result, err
			}
			result.MetadataUpdated++
		}
	}
	return result, nil
}
