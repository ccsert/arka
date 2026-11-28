package license

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

type cyclonedxComponent struct {
	Name       string
	Version    string
	PURL       string
	Components []cyclonedxComponent
	Licenses   []struct {
		Expression string
		License    struct{ ID, Name string }
	}
}

type spdxPackage struct {
	Name, VersionInfo, LicenseConcluded, LicenseDeclared string
	ExternalRefs                                         []struct{ ReferenceType, ReferenceLocator string }
}

type componentKey struct{ name, version string }

func ExtractSBOM(cyclonedx, spdx json.RawMessage) (domain.LicenseEvidence, error) {
	var cdx struct{ Components []cyclonedxComponent }
	var spdxDoc struct{ Packages []spdxPackage }
	if len(cyclonedx) != 0 {
		if err := json.Unmarshal(cyclonedx, &cdx); err != nil {
			return domain.LicenseEvidence{}, err
		}
	}
	if len(spdx) != 0 {
		if err := json.Unmarshal(spdx, &spdxDoc); err != nil {
			return domain.LicenseEvidence{}, err
		}
	}
	var cdxRecords, spdxRecords []domain.ComponentLicense
	var visit func([]cyclonedxComponent)
	visit = func(components []cyclonedxComponent) {
		for _, item := range components {
			appendComponent := func(raw string, displayName bool) {
				cdxRecords = append(cdxRecords, component(item.Name, item.Version, item.PURL, raw, displayName))
			}
			for _, entry := range item.Licenses {
				switch {
				case strings.TrimSpace(entry.Expression) != "":
					appendComponent(entry.Expression, false)
				case strings.TrimSpace(entry.License.ID) != "":
					appendComponent(entry.License.ID, false)
				default:
					appendComponent(entry.License.Name, true)
				}
			}
			if len(item.Licenses) == 0 {
				appendComponent("", false)
			}
			visit(item.Components)
		}
	}
	visit(cdx.Components)
	for _, item := range spdxDoc.Packages {
		purl := ""
		for _, ref := range item.ExternalRefs {
			if strings.EqualFold(ref.ReferenceType, "purl") {
				purl = ref.ReferenceLocator
				break
			}
		}
		raw := strings.TrimSpace(item.LicenseConcluded)
		if raw == "" || strings.EqualFold(raw, "NOASSERTION") {
			if strings.TrimSpace(item.LicenseDeclared) != "" {
				raw = item.LicenseDeclared
			}
		}
		spdxRecords = append(spdxRecords, component(item.Name, item.VersionInfo, purl, raw, false))
	}
	return mergeDocuments(cdxRecords, spdxRecords), nil
}

func component(name, version, purl, raw string, displayName bool) domain.ComponentLicense {
	raw = strings.TrimSpace(raw)
	expr, err := Normalize(raw)
	if err != nil && displayName {
		expr, _ = Normalize(names[strings.ToLower(raw)])
	}
	return domain.ComponentLicense{ComponentName: name, ComponentVersion: version, PURL: strings.TrimSpace(purl),
		RawExpression: raw, NormalizedExpression: expr, IsUnknown: expr == ""}
}

func mergeDocuments(cdx, spdx []domain.ComponentLicense) domain.LicenseEvidence {
	// Use package URLs when available. Name and version can bridge the formats
	// only when they identify at most one distinct package URL.
	urls := make(map[componentKey]string)
	for _, records := range [][]domain.ComponentLicense{cdx, spdx} {
		for _, row := range records {
			if row.PURL == "" {
				continue
			}
			key := componentKey{row.ComponentName, row.ComponentVersion}
			if prior, ok := urls[key]; ok && prior != row.PURL {
				urls[key] = " "
			} else {
				urls[key] = row.PURL
			}
		}
	}
	type identity struct{ name, version, purl string }
	type representations struct{ cdx, spdx []domain.ComponentLicense }
	groups := make(map[identity]*representations)
	var order []identity
	for format, records := range [][]domain.ComponentLicense{cdx, spdx} {
		for _, row := range records {
			key := identity{name: row.ComponentName, version: row.ComponentVersion}
			if url := urls[componentKey{key.name, key.version}]; row.PURL == "" && url != " " {
				row.PURL = url
			}
			if row.PURL != "" {
				key = identity{purl: row.PURL, version: row.ComponentVersion}
			}
			group := groups[key]
			if group == nil {
				group = new(representations)
				groups[key] = group
				order = append(order, key)
			}
			if format == 0 {
				group.cdx = append(group.cdx, row)
			} else {
				group.spdx = append(group.spdx, row)
			}
		}
	}
	out := domain.LicenseEvidence{Expressions: []string{}, Components: []domain.ComponentLicense{}, ComponentCount: len(order)}
	identifiers := make(map[string]bool)
	for _, key := range order {
		group := groups[key]
		records := group.cdx
		hasKnown := func(rows []domain.ComponentLicense) bool {
			return slices.ContainsFunc(rows, func(row domain.ComponentLicense) bool { return !row.IsUnknown })
		}
		// CycloneDX is the primary component inventory. SPDX fills components
		// missing there and can provide a declaration for an unknown component.
		if len(records) == 0 || (!hasKnown(records) && hasKnown(group.spdx)) {
			records = group.spdx
		}
		seen := make(map[string]bool)
		unknown := false
		for _, row := range records {
			key := row.NormalizedExpression
			if row.IsUnknown {
				unknown = true
				key = "?" + row.RawExpression
			} else {
				identifiers[key] = true
			}
			if !seen[key] {
				seen[key] = true
				out.Components = append(out.Components, row)
			}
		}
		if unknown {
			out.UnknownComponentCount++
		}
	}
	for id := range identifiers {
		out.Expressions = append(out.Expressions, id)
	}
	slices.Sort(out.Expressions)
	return out
}
