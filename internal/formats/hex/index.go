package hex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type release struct {
	Version    string `json:"version"`
	URL        string `json:"url"`
	Checksum   string `json:"checksum"`
	InsertedAt string `json:"inserted_at,omitempty"`
}
type packageIndex struct {
	Name     string          `json:"name"`
	Releases []release       `json:"releases"`
	Meta     json.RawMessage `json:"meta"`
}

func makeRelease(root string, c *spi.Coordinate, a domain.Asset) release {
	return release{c.Version, root + "/" + releasePath(c), a.SHA256, a.CreatedAt.UTC().Format(time.RFC3339Nano)}
}

func (d *Driver) walkTarballs(ctx context.Context, rt spi.Runtime, repo domain.Repository, prefix string, visit func(*spi.Coordinate, domain.Asset) error) error {
	return spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(a domain.Asset) error {
		p, c, err := d.ParsePath(a.Path)
		if err != nil || c == nil || p != archivePath(c) || !strings.HasPrefix(p, prefix) {
			return nil
		}
		return visit(c, a)
	})
}

func (d *Driver) servePackage(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, c *spi.Coordinate, root string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	out := packageIndex{Name: c.Name, Releases: []release{}, Meta: json.RawMessage("{}")}
	seen := map[string]bool{}
	for _, member := range members {
		start := len(out.Releases)
		add := func(v release) error {
			if seen[v.Version] || !spi.ValidPackageSemver(v.Version) {
				return nil
			}
			candidate := *c
			candidate.Version = v.Version
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, archivePath(&candidate))
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				seen[v.Version] = true
				return nil
			}
			if visible {
				seen[v.Version] = true
				v.URL = root + "/" + releasePath(&candidate)
				out.Releases = append(out.Releases, v)
			}
			return err
		}
		if member.Type == domain.RepoTypeProxy {
			data, err := spi.ReadPackageMetadata(ctx, rt, member, packagePath(c))
			if spi.PackageMemberMiss(err, req) || domain.IsCode(err, domain.ErrCodeQuarantined) {
				continue
			}
			if err != nil {
				return err
			}
			var upstream packageIndex
			if json.Unmarshal(data, &upstream) != nil || upstream.Releases == nil {
				return domain.UpstreamError("invalid Hex package metadata", nil)
			}
			for _, v := range upstream.Releases {
				if err := add(v); err != nil {
					return err
				}
			}
			if start == 0 && len(out.Releases) > 0 && len(upstream.Meta) > 0 {
				out.Meta = upstream.Meta
			}
			continue
		}
		err := d.walkTarballs(ctx, rt, member, "tarballs/"+c.Name+"-", func(v *spi.Coordinate, a domain.Asset) error {
			return add(makeRelease(root, v, a))
		})
		if err != nil {
			return err
		}
		if start == 0 && len(out.Releases) > 0 {
			versions := slices.Clone(out.Releases)
			slices.SortFunc(versions, func(a, b release) int { return -spi.ComparePackageSemver(a.Version, b.Version) })
			latest := *c
			latest.Version = versions[0].Version
			raw, err := spi.ReadStoredPackageMetadata(ctx, rt, member, archivePath(&latest)+".json")
			if err == nil {
				out.Meta = json.RawMessage(raw)
			} else if !spi.PackageMemberMiss(err, req) && !domain.IsCode(err, domain.ErrCodeQuarantined) && !domain.IsCode(err, domain.ErrCodeForbidden) {
				return err
			}
		}
	}
	if len(out.Releases) == 0 {
		return domain.NotFound("Hex package not found")
	}
	slices.SortFunc(out.Releases, func(a, b release) int { return -spi.ComparePackageSemver(a.Version, b.Version) })
	return spi.ServePackageJSON(w, r, "application/json", out)
}

func serveRelease(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, c *spi.Coordinate, root string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	for _, member := range members {
		p := archivePath(c)
		asset, err := spi.CheckDownloadAllowed(ctx, rt, member, p)
		if member.Type == domain.RepoTypeProxy {
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				if spi.PackageMemberMiss(err, req) {
					continue
				}
				return err
			}
			raw, err := spi.ReadPackageMetadata(ctx, rt, member, releasePath(c))
			if spi.PackageMemberMiss(err, req) {
				continue
			}
			if err != nil {
				return err
			}
			var fields map[string]json.RawMessage
			if json.Unmarshal(raw, &fields) != nil || fields == nil {
				return domain.UpstreamError("invalid Hex release metadata", nil)
			}
			fields["url"], _ = json.Marshal(root + "/" + releasePath(c))
			fields["download_url"], _ = json.Marshal(root + "/" + p)
			return spi.ServePackageJSON(w, r, "application/json", fields)
		}
		if spi.PackageMemberMiss(err, req) {
			continue
		}
		if err != nil {
			return err
		}
		raw, err := spi.ReadStoredPackageMetadata(ctx, rt, member, p+".json")
		if err != nil {
			return err
		}
		var meta map[string]json.RawMessage
		if err := json.Unmarshal(raw, &meta); err != nil {
			return err
		}
		requirements := meta["requirements"]
		if len(requirements) == 0 || string(requirements) == "[]" {
			requirements = json.RawMessage("{}")
		}
		return spi.ServePackageJSON(w, r, "application/json", struct {
			release
			Meta         json.RawMessage `json:"meta"`
			Requirements json.RawMessage `json:"requirements"`
			DownloadURL  string          `json:"download_url"`
		}{makeRelease(root, c, asset), raw, requirements, root + "/" + p})
	}
	return domain.NotFound("Hex release not found")
}

func (d *Driver) serveTextIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, rel string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	names := map[string]bool{}
	entries := map[string]bool{}
	seen := map[string]bool{}
	for _, member := range members {
		add := func(c *spi.Coordinate) error {
			key := c.Name + " " + c.Version
			if seen[key] {
				return nil
			}
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, archivePath(c))
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				seen[key] = true
				return nil
			}
			if visible {
				seen[key] = true
				names[c.Name] = true
				entries[key] = true
			}
			return err
		}
		if member.Type == domain.RepoTypeProxy {
			raw, err := spi.ReadPackageMetadata(ctx, rt, member, "versions")
			if spi.PackageMemberMiss(err, req) || domain.IsCode(err, domain.ErrCodeQuarantined) {
				continue
			}
			if err != nil {
				return err
			}
			s := bufio.NewScanner(bytes.NewReader(raw))
			for s.Scan() {
				fields := strings.Fields(s.Text())
				if len(fields) != 2 || !namePattern.MatchString(fields[0]) || !spi.ValidPackageSemver(fields[1]) {
					continue
				}
				if err := add(&spi.Coordinate{Name: fields[0], Version: fields[1]}); err != nil {
					return err
				}
			}
			if err := s.Err(); err != nil {
				return err
			}
			continue
		}
		if err := d.walkTarballs(ctx, rt, member, "tarballs/", func(c *spi.Coordinate, _ domain.Asset) error { return add(c) }); err != nil {
			return err
		}
	}
	if rel == "names" {
		entries = names
	}
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var body string
	if len(keys) > 0 {
		body = strings.Join(keys, "\n") + "\n"
	}
	spi.ServePackageData(w, r, "text/plain; charset=utf-8", []byte(body))
	return nil
}
