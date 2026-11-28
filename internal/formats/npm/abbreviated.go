package npm

import (
	"encoding/json"
	"mime"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

const installMetadataType = "application/vnd.npm.install-v1+json"

func acceptsInstallMetadata(values []string) bool {
	media := ""
	best := 0.0
	for _, value := range values {
		for _, variant := range strings.Split(value, ",") {
			candidate, params, err := mime.ParseMediaType(strings.TrimSpace(variant))
			if err != nil || (candidate != "application/json" && candidate != installMetadataType) {
				continue
			}
			q := 1.0
			if quality, ok := params["q"]; ok {
				q, err = strconv.ParseFloat(quality, 64)
			}
			if err == nil && q > best && q <= 1 {
				media, best = candidate, q
			}
		}
	}
	return media == installMetadataType
}

var installFields = []string{
	"name", "version", "deprecated", "dependencies", "acceptDependencies",
	"optionalDependencies", "devDependencies", "bundleDependencies", "bundledDependencies",
	"peerDependencies", "peerDependenciesMeta", "bin", "directories", "dist", "engines",
	"_hasShrinkwrap", "hasInstallScript", "funding", "cpu", "os", "libc",
}

func abbreviatePackument(raw []byte) ([]byte, error) {
	var source struct {
		Name     json.RawMessage
		Modified json.RawMessage
		DistTags json.RawMessage `json:"dist-tags"`
		Time     struct{ Modified json.RawMessage }
		Versions map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil, domain.Internal("invalid stored npm packument", err)
	}
	if source.Modified == nil {
		source.Modified = source.Time.Modified
	}
	for version, input := range source.Versions {
		var manifest map[string]json.RawMessage
		if err := json.Unmarshal(input, &manifest); err != nil {
			return nil, domain.Internal("invalid stored npm manifest", err)
		}
		install := make(map[string]json.RawMessage, len(installFields))
		for _, field := range installFields {
			if value, ok := manifest[field]; ok {
				install[field] = value
			}
		}
		if install["hasInstallScript"] == nil && manifest["scripts"] != nil {
			var scripts map[string]json.RawMessage
			if json.Unmarshal(manifest["scripts"], &scripts) == nil {
				if scripts["preinstall"] != nil || scripts["install"] != nil || scripts["postinstall"] != nil {
					install["hasInstallScript"] = json.RawMessage("true")
				}
			}
		}
		source.Versions[version] = mustMarshalRaw(install)
	}
	return json.Marshal(struct {
		Name     json.RawMessage            `json:"name"`
		Modified json.RawMessage            `json:"modified,omitempty"`
		DistTags json.RawMessage            `json:"dist-tags"`
		Versions map[string]json.RawMessage `json:"versions"`
	}{source.Name, source.Modified, source.DistTags, source.Versions})
}
