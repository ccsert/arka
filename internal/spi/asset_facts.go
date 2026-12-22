package spi

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

// CompanionReader returns only small, readable, local metadata objects.
// Missing, denied and malformed companions must not imply a positive status.
type CompanionReader func(path string) []byte

type AssetFacts struct {
	Aliases         []string
	Withdrawn       *bool
	RequiredSDK     string
	DependencyNames []string
}

type AssetFactsProvider interface {
	AssetFacts(domain.Asset, domain.Artifact, CompanionReader) AssetFacts
}

// RegistryAliases matches the exact version in the package's current tag map.
func RegistryAliases(asset domain.Asset, art domain.Artifact, read CompanionReader) AssetFacts {
	pkg, _, ok := strings.Cut(asset.Path, "/-/")
	if !ok || art.Version == "" {
		return AssetFacts{}
	}
	var doc struct {
		Name string            `json:"name"`
		Tags map[string]string `json:"dist-tags"`
	}
	if json.Unmarshal(read(pkg+"/packument.json"), &doc) != nil || doc.Name != pkg {
		return AssetFacts{}
	}
	var facts AssetFacts
	for name, version := range doc.Tags {
		if version == art.Version {
			facts.Aliases = append(facts.Aliases, name)
		}
	}
	slices.Sort(facts.Aliases)
	return facts
}
