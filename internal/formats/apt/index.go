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
	if req.Repository.Type == domain.RepoTypeProxy {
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
		data, err := spi.ReadProxyDownload(r.Context(), rt, req.Repository, req.RelPath, spi.ProxyCacheOptions{Mutable: true, ContentType: ct, MaxBytes: maxIndex})
		if err != nil {
			return err
		}
		serveIndexBytes(w, r, ct, data)
		return nil
	}
	signedRelease := len(parts) == 3 && (parts[2] == "InRelease" || parts[2] == "Release.gpg")
	if signedRelease {
		if signer == nil {
			return domain.NotFound("APT signature not found")
		}
		_, ok, err := signer.PublicKeyArmored(r.Context(), req.Repository)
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
	ctx := r.Context()
	cfg, err := readConfig(req.Repository.FormatConfig)
	if err != nil {
		return err
	}
	if len(cfg.Distributions) > 0 && !contains(cfg.Distributions, parts[1]) {
		return domain.NotFound("APT distribution not found")
	}
	members, err := repositories(ctx, req, rt)
	if err != nil {
		return err
	}
	catalog, err := collectCatalog(ctx, rt, members, parts[1], isRelease)
	if err != nil {
		return err
	}
	var data []byte
	if isPackages {
		target := indexTarget{parts[2], strings.TrimPrefix(parts[3], "binary-")}
		data, err = catalog.packages(ctx, rt, parts[1], target)
		if err == nil && parts[4] == "Packages.gz" {
			data = gzipBytes(data)
		}
	} else {
		_, data, err = catalog.release(ctx, rt, cfg, parts[1])
	}
	if err == nil && signedRelease {
		var signed bool
		if parts[2] == "InRelease" {
			data, signed, err = signer.SignClearsign(ctx, req.Repository, data)
		} else {
			ct = "application/pgp-signature"
			data, signed, err = signer.SignDetachedASCII(ctx, req.Repository, data)
		}
		if err == nil && !signed {
			return domain.NotFound("APT signature not found")
		}
	}
	if err == nil {
		serveIndexBytes(w, r, ct, data)
	}
	return err
}

func serveIndexBytes(w http.ResponseWriter, r *http.Request, ct string, data []byte) {
	w.Header().Set("Content-Type", ct)
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func readProxy(ctx context.Context, rt spi.Runtime, repo domain.Repository, p, ct string) ([]byte, error) {
	return spi.ReadProxyAsset(ctx, rt, repo, p, spi.ProxyCacheOptions{Mutable: true, ContentType: ct, MaxBytes: maxIndex})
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
}

type catalog struct {
	members []catalogMember
	updated time.Time
	count   int64
}

func collectCatalog(ctx context.Context, rt spi.Runtime, repos []domain.Repository, dist string, inventory bool) (catalog, error) {
	var out catalog
	for _, repo := range repos {
		member := catalogMember{repo: repo}
		switch repo.Type {
		case domain.RepoTypeHosted:
			err := spi.WalkRepositoryAssets(ctx, rt, repo.ID, "pool/", func(asset domain.Asset) error {
				if !validPath(asset.Path) || !strings.HasPrefix(asset.Path, "pool/") || !strings.HasSuffix(asset.Path, ".deb") {
					return nil
				}
				meta, body, err := rt.GetAsset(ctx, repo, asset.Path)
				if domain.IsCode(err, domain.ErrCodeNotFound) {
					return nil
				}
				if err != nil {
					return err
				}
				c, err := readDeb(body, asset.Path)
				_ = body.Close()
				if err != nil {
					return err
				}
				c["filename"] = asset.Path
				c["size"] = strconv.FormatInt(meta.SizeBytes, 10)
				c["md5sum"], c["sha1"], c["sha256"] = meta.MD5, meta.SHA1, meta.SHA256
				member.packages = append(member.packages, c)
				out.updated = maxTime(out.updated, meta.UpdatedAt)
				out.count++
				return nil
			})
			if err != nil {
				return out, err
			}
		case domain.RepoTypeProxy:
			if inventory {
				raw, err := readProxy(ctx, rt, repo, "dists/"+dist+"/Release", "text/plain")
				if domain.IsCode(err, domain.ErrCodeNotFound) {
					raw, err = readProxy(ctx, rt, repo, "dists/"+dist+"/InRelease", "text/plain")
					if err == nil {
						// Only the cleartext body is needed to find component and architecture names.
						if _, body, ok := strings.Cut(string(raw), "\n\n"); ok && bytes.HasPrefix(raw, []byte("-----BEGIN PGP SIGNED MESSAGE-----")) {
							body, _, _ = strings.Cut(body, "\n-----BEGIN PGP SIGNATURE-----")
							raw = []byte(body)
						}
					}
				}
				if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
					return out, err
				}
				if stanzas := parseControl(raw); len(stanzas) > 0 {
					member.release = stanzas[0]
					if date, err := time.Parse(time.RFC1123, member.release["date"]); err == nil {
						out.updated = maxTime(out.updated, date)
					}
				}
			}
		default:
			continue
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

func proxyPackages(ctx context.Context, rt spi.Runtime, repo domain.Repository, p string) ([]control, error) {
	raw, err := readProxy(ctx, rt, repo, p, "text/plain")
	if !domain.IsCode(err, domain.ErrCodeNotFound) {
		return parseControl(raw), err
	}
	raw, err = readProxy(ctx, rt, repo, p+".gz", "application/gzip")
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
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

func (c catalog) packages(ctx context.Context, rt spi.Runtime, dist string, target indexTarget) ([]byte, error) {
	byID, paths := map[[3]string]control{}, map[string]bool{}
	for _, member := range c.members {
		list := member.packages
		if member.repo.Type == domain.RepoTypeProxy {
			var err error
			list, err = proxyPackages(ctx, rt, member.repo, "dists/"+dist+"/"+target.path())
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
				p["filename"] = filename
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

func (c catalog) release(ctx context.Context, rt spi.Runtime, cfg config, dist string) ([]indexFile, []byte, error) {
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
	comps, arches := sortedKeys(components), sortedKeys(architectures)
	var files []indexFile
	for _, comp := range comps {
		for _, arch := range arches {
			target := indexTarget{comp, arch}
			raw, err := c.packages(ctx, rt, dist, target)
			if err != nil {
				return nil, nil, err
			}
			files = append(files, indexFile{target.path(), "text/plain; charset=utf-8", raw},
				indexFile{target.path() + ".gz", "application/gzip", gzipBytes(raw)})
		}
	}
	date := c.updated
	if date.IsZero() {
		date = time.Unix(0, 0)
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "Origin: Arka\nLabel: Arka\nSuite: %s\nCodename: %s\nDate: %s\nArchitectures: %s\nComponents: %s\n",
		dist, dist, date.UTC().Format(http.TimeFormat), strings.Join(arches, " "), strings.Join(comps, " "))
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

func (*Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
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
	catalog, err := collectCatalog(ctx, rt, []domain.Repository{repo}, "", false)
	if err != nil {
		return spi.ReindexResult{}, err
	}
	result := spi.ReindexResult{ArtifactsIndexed: catalog.count}
	seen := map[string]bool{}
	for _, dist := range cfg.Distributions {
		if seen[dist] {
			continue
		}
		seen[dist] = true
		files, release, err := catalog.release(ctx, rt, cfg, dist)
		if err != nil {
			return result, err
		}
		files = append(files, indexFile{"Release", "text/plain; charset=utf-8", release})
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
