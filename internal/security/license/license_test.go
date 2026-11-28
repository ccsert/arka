package license

import (
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func TestSPDXPolicy(t *testing.T) {
	for _, tc := range []struct {
		expression, normalized string
		want                   domain.LicenseOutcome
	}{
		{"mit or gpl-3.0-only", "MIT OR GPL-3.0-only", domain.LicensePass},
		{"MIT AND GPL-3.0-only", "MIT AND GPL-3.0-only", domain.LicenseBlocked},
		{"GPL-2.0-only WITH classpath-exception-2.0", "GPL-2.0-only WITH Classpath-exception-2.0", domain.LicensePass},
		{"GPL-2.0-with-classpath-exception", "GPL-2.0-only WITH Classpath-exception-2.0", domain.LicensePass},
		{"GPL-2.0-with-GCC-exception", "GPL-2.0-only WITH GCC-exception-2.0", domain.LicenseBlocked},
		{"GPL-2.0-only", "GPL-2.0-only", domain.LicenseBlocked},
		{"apache-2.0 WITH llvm-exception", "Apache-2.0 WITH LLVM-exception", domain.LicenseBlocked},
		{"apache-2.0", "Apache-2.0", domain.LicensePass},
		{"(MIT OR Apache-2.0) AND (BSD-3-Clause OR GPL-3.0-only)", "(MIT OR Apache-2.0) AND (BSD-3-Clause OR GPL-3.0-only)", domain.LicensePass},
		{"MIT OR Apache-2.0 AND GPL-3.0-only", "MIT OR Apache-2.0 AND GPL-3.0-only", domain.LicensePass},
		{"LICENSEREF-Internal", "LicenseRef-internal", domain.LicensePass},
		{"DocumentRef-Upstream:LicenseRef-Internal", "DocumentRef-upstream:LicenseRef-internal", domain.LicensePass},
		{"gpl-3.0+", "GPL-3.0-or-later", domain.LicensePass},
		{"SSPL-1.0", "SSPL-1.0", domain.LicenseBlocked},
		{"", "", domain.LicenseBlocked},
		{"NONE", "", domain.LicenseBlocked},
		{"NOASSERTION", "", domain.LicenseBlocked},
		{"(MIT OR)", "", domain.LicenseBlocked},
		{"not-a-license", "", domain.LicenseBlocked},
		{"MIT WITH invalid-exception", "", domain.LicenseBlocked},
		{"(MIT OR Apache-2.0) WITH LLVM-exception", "", domain.LicenseBlocked},
		{"MIT +", "", domain.LicenseBlocked},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			spec := domain.LicensePolicy{Mode: domain.LicenseEnforce, BlockUnknown: true,
				Allowed: []string{"MIT", "Apache-2.0", "Apache-2.0 WITH LLVM-exception", "BSD-3-Clause",
					"GPL-2.0-only WITH Classpath-exception-2.0", "LicenseRef-internal", "DocumentRef-upstream:LicenseRef-internal", "GPL-3.0-or-later"},
				Denied: []string{"GPL-2.0-only", "GPL-3.0-only", "Apache-2.0 WITH LLVM-exception", "SSPL-1.0"}}
			row := component("package", "1", "", tc.expression, false)
			if row.NormalizedExpression != tc.normalized {
				t.Fatalf("normalized = %q, want %q", row.NormalizedExpression, tc.normalized)
			}
			evidence := mergeDocuments([]domain.ComponentLicense{row}, nil)
			result := Compile(spec).Evaluate(&evidence, "path", time.Now())
			if result.Outcome != tc.want {
				t.Fatalf("outcome = %s, want %s (%+v)", result.Outcome, tc.want, result.Violations)
			}
			if row.IsUnknown {
				spec.BlockUnknown = false
				if got := Compile(spec).Evaluate(&evidence, "path", time.Now()); got.Outcome != domain.LicenseUnknown {
					t.Fatalf("permissive unknown: %+v", got)
				}
			}
		})
	}
}

func TestSPDXExemptionScopeAndExpiry(t *testing.T) {
	now := time.Now()
	row := component("lib", "2", "pkg:generic/lib@2", "GPL-3.0-only", false)
	evidence := mergeDocuments([]domain.ComponentLicense{row}, nil)
	spec := domain.LicensePolicy{Mode: domain.LicenseEnforce, Denied: []string{"GPL-3.0-only"},
		Exemptions: []domain.LicenseExemption{{AssetPath: "dir/lib.tgz", PURL: row.PURL, PackageName: row.ComponentName,
			LicenseExpression: row.NormalizedExpression, Reason: "approved", ExpiresAt: now.Add(time.Hour)}}}
	for _, tc := range []struct {
		path string
		at   time.Time
		want domain.LicenseOutcome
	}{
		{"dir/lib.tgz", now, domain.LicenseExempted},
		{"lib.tgz", now, domain.LicenseBlocked},
		{"dir/lib.tgz", now.Add(time.Hour), domain.LicenseBlocked},
	} {
		result := Compile(spec).Evaluate(&evidence, tc.path, tc.at)
		if result.Outcome != tc.want || result.Violations[0].Exempted != (tc.want == domain.LicenseExempted) {
			t.Fatalf("%+v: %+v", tc, result)
		}
	}
	spec.Mode = domain.LicenseAudit
	if got := Compile(spec).Evaluate(&evidence, "dir/lib.tgz", now.Add(time.Hour)); got.Outcome != domain.LicenseAuditViolation {
		t.Fatalf("audit: %+v", got)
	}
}

func TestExtractSBOM(t *testing.T) {
	cdx := []byte(`{"bomFormat":"CycloneDX","specVersion":"1.5","components":[
	 {"name":"lib","version":"1","purl":"pkg:generic/lib@1","licenses":[{"expression":"mit OR gpl-3.0-only"}]},
	 {"name":"lib","version":"1","purl":"pkg:generic/lib@1","licenses":[{"expression":"MIT OR GPL-3.0-only"}]},
	 {"name":"named","licenses":[{"license":{"name":"Apache License 2.0"}}],"components":[{"name":"nested","licenses":[{"license":{"id":"BSD-3-Clause"}}]}]},
	 {"name":"missing"},{"name":"invalid","licenses":[{"license":{"name":"not a license"}}]}]}`)
	spdx := []byte(`{"spdxVersion":"SPDX-2.3","packages":[
	 {"name":"lib","versionInfo":"1","licenseConcluded":"GPL-3.0-only"},
	 {"name":"missing","licenseConcluded":"NOASSERTION","licenseDeclared":"MIT"},
	 {"name":"spdx-only","versionInfo":"2","licenseConcluded":"ISC","licenseDeclared":"GPL-3.0-only",
	  "externalRefs":[{"referenceType":"purl","referenceLocator":"pkg:generic/spdx-only@2"}]},
	 {"name":"explicit-none","licenseConcluded":"NONE","licenseDeclared":"MIT"}]}`)
	v, err := ExtractSBOM(cdx, spdx)
	if err != nil || v.ComponentCount != 7 || v.UnknownComponentCount != 2 || len(v.Components) != 7 ||
		len(v.Expressions) != 5 || v.Components[0].NormalizedExpression != "MIT OR GPL-3.0-only" ||
		v.Components[3].NormalizedExpression != "MIT" || v.Components[5].NormalizedExpression != "ISC" ||
		v.Components[5].PURL != "pkg:generic/spdx-only@2" {
		t.Fatalf("unexpected evidence: %+v (%v)", v, err)
	}
}

func TestExtractSBOMPreservesVersionsWithSameVersionlessPURL(t *testing.T) {
	cdx := []byte(`{"components":[
	 {"name":"lib","version":"1","purl":"pkg:generic/lib","licenses":[{"license":{"id":"MIT"}}]},
	 {"name":"lib","version":"2","purl":"pkg:generic/lib","licenses":[{"license":{"id":"MIT"}}]}]}`)
	evidence, err := ExtractSBOM(cdx, nil)
	if err != nil || evidence.ComponentCount != 2 || len(evidence.Components) != 2 || len(evidence.Expressions) != 1 {
		t.Fatalf("versionless PURL evidence: %+v (%v)", evidence, err)
	}
}
