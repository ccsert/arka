package rpm

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type config struct {
	RepodataDepth int `json:"repodataDepth"`
}

func readConfig(raw json.RawMessage) (config, error) {
	var cfg config
	if len(raw) != 0 && json.Unmarshal(raw, &cfg) != nil || cfg.RepodataDepth < 0 || cfg.RepodataDepth > 5 {
		return cfg, domain.InvalidInput("repodataDepth must be an integer between 0 and 5")
	}
	return cfg, nil
}

func splitMetadataPath(p string) (prefix, local string, ok bool) {
	if strings.HasPrefix(p, "repodata/") {
		return "", p, true
	}
	root, name, found := strings.Cut(p, "/repodata/")
	if found {
		return root + "/", "repodata/" + name, true
	}
	return "", "", false
}

func packagePrefix(p string, depth int) (string, bool) {
	remaining := p
	for range depth {
		_, rest, found := strings.Cut(remaining, "/")
		if !found || rest == "" {
			return "", false
		}
		remaining = rest
	}
	prefix := p[:len(p)-len(remaining)]
	_, _, metadata := splitMetadataPath(p)
	return prefix, !metadata
}

func rpmAssetPath(p string) bool {
	return validPath(p) && strings.HasSuffix(p, ".rpm")
}

func metadataPrefixes(ctx context.Context, rt spi.Runtime, member spi.MetadataMember, depth int) ([]string, error) {
	if depth == 0 {
		return []string{""}, nil
	}
	assets, err := member.Inventory(ctx, rt, "", rpmAssetPath)
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool)
	for _, asset := range assets {
		if prefix, ok := packagePrefix(asset.Path, depth); ok {
			set[prefix] = true
		}
	}
	prefixes := make([]string, 0, len(set))
	for prefix := range set {
		prefixes = append(prefixes, prefix)
	}
	slices.Sort(prefixes)
	return prefixes, nil
}
