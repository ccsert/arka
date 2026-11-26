package security

import (
	"encoding/json"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

func ValidateAndParseSBOM(format string, rawJSON []byte) (version string, count int, err error) {
	var doc struct {
		SPDXVersion string            `json:"spdxVersion"`
		SPDXID      string            `json:"SPDXID"`
		Name        string            `json:"name"`
		Packages    []json.RawMessage `json:"packages"`
		BOMFormat   string            `json:"bomFormat"`
		SpecVersion string            `json:"specVersion"`
		Components  []json.RawMessage `json:"components"`
	}
	if json.Unmarshal(rawJSON, &doc) != nil {
		return "", 0, domain.InvalidInput("invalid SBOM JSON")
	}
	var components []json.RawMessage
	switch format {
	case "spdx":
		if !strings.HasPrefix(doc.SPDXVersion, "SPDX-") || len(doc.SPDXVersion) == len("SPDX-") {
			return "", 0, domain.InvalidInput("SPDX document requires spdxVersion")
		}
		if doc.SPDXID != "SPDXRef-DOCUMENT" || strings.TrimSpace(doc.Name) == "" {
			return "", 0, domain.InvalidInput("SPDX document requires SPDXID=SPDXRef-DOCUMENT and name")
		}
		version, components = doc.SPDXVersion, doc.Packages
	case "cyclonedx":
		if doc.BOMFormat != "CycloneDX" || strings.TrimSpace(doc.SpecVersion) == "" {
			return "", 0, domain.InvalidInput("CycloneDX document requires bomFormat and specVersion")
		}
		version, components = doc.SpecVersion, doc.Components
	default:
		return "", 0, domain.InvalidInput("unsupported SBOM format")
	}
	for _, component := range components {
		if len(component) == 0 || component[0] != '{' {
			return "", 0, domain.InvalidInput("SBOM component must be a JSON object")
		}
	}
	return version, len(components), nil
}
