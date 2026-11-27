package cocoapods

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func serveVersionIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) error {
	members, err := spi.PackageMembers(r.Context(), rt, req)
	if err != nil {
		return err
	}
	for _, member := range members {
		data := []byte("---\nmin: 1.0.0\nlast: 1.15.2\nprefix_lengths:\n- 1\n- 1\n- 1\n")
		if member.Type == domain.RepoTypeProxy {
			data, err = spi.ReadPackageMetadata(r.Context(), rt, member, versionIndex)
			if spi.PackageMemberMiss(err, req) {
				continue
			}
			if err != nil {
				return err
			}
		}
		spi.ServePackageData(w, r, "text/yaml", data)
		return nil
	}
	return domain.NotFound("CocoaPods version index not found")
}

func checkPodArchives(ctx context.Context, rt spi.Runtime, repo domain.Repository, c *spi.Coordinate) error {
	prefix := "pods/" + c.Name + "/" + c.Version + "/"
	return spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(asset domain.Asset) error {
		if !strings.HasPrefix(asset.Path, prefix) || archiveMediaType(asset.Path) == "" {
			return nil
		}
		_, err := spi.CheckDownloadAllowed(ctx, rt, repo, asset.Path)
		return err
	})
}

func (d *Driver) serveShard(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, rel string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	want := strings.Join(shardIndex.FindStringSubmatch(rel)[1:], "/")
	entries := map[string]map[string]bool{}
	seen := map[string]bool{}
	for _, member := range members {
		add := func(name, version string) error {
			if !podName.MatchString(name) || !podVersion.MatchString(version) || shard(name) != want {
				return nil
			}
			p := specPath(name, version)
			if seen[p] {
				return nil
			}
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, p)
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				seen[p] = true
				return nil
			}
			if err != nil || !visible {
				return err
			}
			seen[p] = true
			if err := checkPodArchives(ctx, rt, member, &spi.Coordinate{Name: name, Version: version}); err != nil {
				if domain.IsCode(err, domain.ErrCodeQuarantined) || spi.PackageMemberMiss(err, req) || domain.IsCode(err, domain.ErrCodeForbidden) {
					return nil
				}
				return err
			}
			if entries[name] == nil {
				entries[name] = map[string]bool{}
			}
			entries[name][version] = true
			return nil
		}
		if member.Type == domain.RepoTypeProxy {
			data, err := spi.ReadPackageMetadata(ctx, rt, member, rel)
			if spi.PackageMemberMiss(err, req) || domain.IsCode(err, domain.ErrCodeQuarantined) {
				continue
			}
			if err != nil {
				return err
			}
			scanner := bufio.NewScanner(bytes.NewReader(data))
			scanner.Buffer(make([]byte, 4096), spi.PackageMetadataLimit)
			for scanner.Scan() {
				parts := strings.Split(strings.TrimSpace(scanner.Text()), "/")
				for _, v := range parts[1:] {
					if err := add(parts[0], v); err != nil {
						return err
					}
				}
			}
			if err := scanner.Err(); err != nil {
				return err
			}
			continue
		}
		prefix := "Specs/" + want + "/"
		if err := spi.WalkRepositoryAssets(ctx, rt, member.ID, prefix, func(a domain.Asset) error {
			clean, c, err := d.ParsePath(a.Path)
			if err != nil || c == nil || !strings.HasPrefix(clean, prefix) {
				return nil
			}
			return add(c.Name, c.Version)
		}); err != nil {
			return err
		}
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	var out strings.Builder
	for _, name := range names {
		versions := make([]string, 0, len(entries[name]))
		for version := range entries[name] {
			versions = append(versions, version)
		}
		sort.Strings(versions)
		out.WriteString(name + "/" + strings.Join(versions, "/") + "\n")
	}
	spi.ServePackageData(w, r, "text/plain; charset=utf-8", []byte(out.String()))
	return nil
}
