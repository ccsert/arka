package conan

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type packageConfiguration struct {
	Settings map[string]string `json:"settings,omitempty"`
	Options  map[string]string `json:"options,omitempty"`
}

func servePackageSearch(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, route parsedConanRoute, rt spi.Runtime) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	prefix := strings.TrimSuffix(route.cleanPath, "/search") + "/packages/"
	results := make(map[string]packageConfiguration)
	blocked := make(map[string]bool)
	for _, member := range members {
		if err := collectLocalPackages(ctx, req, rt, member, prefix, results, blocked); err != nil {
			return err
		}
		if member.Type != domain.RepoTypeProxy {
			continue
		}
		raw, err := spi.ReadProxyAsset(ctx, rt, member, route.upstreamPath, spi.ProxyCacheOptions{
			Mutable: true, ContentType: "application/json", MaxBytes: spi.PackageMetadataLimit,
		})
		if spi.PackageMemberMiss(err, req) {
			continue
		}
		if err != nil {
			return err
		}
		var upstream map[string]packageConfiguration
		if err := json.Unmarshal(raw, &upstream); err != nil {
			return domain.InvalidState("invalid upstream Conan package search response")
		}
		for id, config := range upstream {
			if _, exists := results[id]; exists || blocked[id] || !spi.ValidPackagePart(id) {
				continue
			}
			// No binary revision is present in this response. Check the logical
			// package resource before advertising an uncached binary.
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, prefix+id+"/latest")
			if err != nil {
				return err
			}
			if visible {
				results[id] = config
			}
		}
	}
	return spi.ServePackageJSON(w, r, "application/json; charset=utf-8", results)
}

func collectLocalPackages(ctx context.Context, req spi.ProtocolRequest, rt spi.Runtime, repo domain.Repository, prefix string, results map[string]packageConfiguration, blocked map[string]bool) error {
	latest := make(map[string]domain.Asset)
	err := spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(asset domain.Asset) error {
		rel, matches := strings.CutPrefix(asset.Path, prefix)
		if !matches || !strings.HasSuffix(rel, "/files/conaninfo.txt") {
			return nil
		}
		p, err := parseConanRoute(asset.Path)
		if err != nil || p.kind != routePackageFile || p.filePath != "conaninfo.txt" {
			return nil
		}
		if _, exists := results[p.pkgID]; exists || blocked[p.pkgID] {
			return nil
		}
		current := latest[p.pkgID]
		if current.Path == "" || asset.UpdatedAt.After(current.UpdatedAt) ||
			(asset.UpdatedAt.Equal(current.UpdatedAt) && asset.Path < current.Path) {
			latest[p.pkgID] = asset
		}
		return nil
	})
	if err != nil {
		return err
	}
	for id, asset := range latest {
		visible, err := spi.PackageEntryVisible(ctx, rt, req, repo, asset.Path)
		if domain.IsCode(err, domain.ErrCodeQuarantined) {
			blocked[id] = true
			continue
		}
		if err != nil {
			return err
		}
		if !visible {
			continue
		}
		info, err := spi.ReadStoredPackageMetadata(ctx, rt, repo, asset.Path)
		if domain.IsCode(err, domain.ErrCodeQuarantined) {
			blocked[id] = true
			continue
		}
		if domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden) {
			continue
		}
		if err != nil {
			return err
		}
		config, err := parsePackageConfiguration(info)
		if err != nil {
			return err
		}
		results[id] = config
	}
	return nil
}

func parsePackageConfiguration(data []byte) (packageConfiguration, error) {
	var config packageConfiguration
	var section *map[string]string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), spi.PackageMetadataLimit)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			switch line {
			case "[settings]":
				section = &config.Settings
			case "[options]":
				section = &config.Options
			default:
				section = nil
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if section != nil && ok && strings.TrimSpace(key) != "" {
			if *section == nil {
				*section = make(map[string]string)
			}
			(*section)[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return config, scanner.Err()
}
