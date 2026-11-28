package license

import (
	"slices"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type Policy struct {
	domain.LicensePolicy
	allowed, denied map[string]bool
}

func Compile(p domain.LicensePolicy) Policy {
	if p.Mode == "" {
		p.Mode = domain.LicenseOff
	}
	return Policy{LicensePolicy: p, allowed: index(p.Allowed), denied: index(p.Denied)}
}

func index(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		out[value] = true
	}
	return out
}

func (p Policy) Evaluate(evidence *domain.LicenseEvidence, path string, now time.Time) domain.LicenseAssessment {
	out := domain.LicenseAssessment{Mode: p.Mode, Outcome: domain.LicensePass, HasEvidence: evidence != nil}
	if evidence != nil {
		out.Evidence = *evidence
	}
	if evidence == nil || evidence.ComponentCount == 0 || evidence.UnknownComponentCount > 0 {
		out.Outcome = domain.LicenseUnknown
	}
	if p.Mode == domain.LicenseOff {
		return out
	}

	records := out.Evidence.Components
	if len(records) == 0 && p.BlockUnknown {
		records = []domain.ComponentLicense{{IsUnknown: true}}
	}
	var blocked bool
	decisions := make(map[string]string)
	for _, row := range records {
		reason, cached := decisions[row.NormalizedExpression]
		if !cached {
			reason = p.violation(row)
			decisions[row.NormalizedExpression] = reason
		}
		if reason == "" {
			continue
		}
		value := row.NormalizedExpression
		if row.IsUnknown {
			value = row.RawExpression
		}
		exempted := slices.ContainsFunc(p.Exemptions, func(rule domain.LicenseExemption) bool {
			return rule.ExpiresAt.After(now) &&
				(rule.AssetPath == "" || rule.AssetPath == path) &&
				(rule.PURL == "" || rule.PURL == row.PURL) &&
				(rule.PackageName == "" || rule.PackageName == row.ComponentName) &&
				(rule.LicenseExpression == "" || rule.LicenseExpression == row.NormalizedExpression)
		})
		out.Violations = append(out.Violations, domain.LicenseViolation{
			ComponentName: row.ComponentName, ComponentVersion: row.ComponentVersion, PURL: row.PURL,
			LicenseExpression: value, Reason: reason, Exempted: exempted,
		})
		blocked = blocked || !exempted
	}
	switch {
	case blocked && p.Mode == domain.LicenseAudit:
		out.Outcome = domain.LicenseAuditViolation
	case blocked:
		out.Outcome = domain.LicenseBlocked
	case len(out.Violations) > 0:
		out.Outcome = domain.LicenseExempted
	}
	return out
}

func (p Policy) violation(row domain.ComponentLicense) string {
	if !row.IsUnknown {
		node, err := parse(row.NormalizedExpression)
		if err == nil {
			return p.evaluate(node)
		}
	}
	if p.BlockUnknown {
		return "unknown_license"
	}
	return ""
}

func (p Policy) evaluate(e *expression) string {
	switch e.operator {
	case conjunction:
		if reason := p.evaluate(e.left); reason != "" {
			return reason
		}
		return p.evaluate(e.right)
	case disjunction:
		left := p.evaluate(e.left)
		if left == "" {
			return ""
		}
		right := p.evaluate(e.right)
		if right == "" {
			return ""
		}
		if right == "denied_license" {
			return right
		}
		return left
	default:
		full := e.String()
		if p.denied[full] {
			return "denied_license"
		}
		if p.allowed[full] {
			return ""
		}
		if p.denied[e.base] {
			return "denied_license"
		}
		if len(p.allowed) > 0 {
			return "license_not_allowed"
		}
		return ""
	}
}
