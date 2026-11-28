import type { AssetLicenseAssessment, ComponentLicense, LicenseExemptionInput, LicensePolicyInput, LicenseViolation, SecurityPolicy } from '../../client/types.gen';

export type LicenseMode = SecurityPolicy['licensePolicyMode'];
export type LicenseOutcome = AssetLicenseAssessment['outcome'];
export type LicenseList = 'allow' | 'deny';

export const licenseModes = ['off', 'audit', 'enforce'] as const;
export const licenseOutcomes = ['pass', 'audit_violation', 'blocked', 'exempted', 'unknown'] as const;

export const licensePresets: Record<LicenseList, readonly string[]> = {
  deny: ['AGPL-3.0-only', 'GPL-3.0-only', 'SSPL-1.0', 'LGPL-3.0-only'],
  allow: ['MIT', 'Apache-2.0', 'BSD-3-Clause', 'ISC'],
};

const spdxId = '(?:(?:DocumentRef-[A-Za-z0-9.-]+:)?LicenseRef-[A-Za-z0-9.-]+|[A-Za-z0-9.-]+\\+?)';
const termSyntax = new RegExp(`^${spdxId}(?: WITH [A-Za-z0-9.-]+)?$`, 'i');

export function addLicenseTerm(entries: string[], raw: string) {
  const term = raw.trim().replace(/\s+/g, ' ').replace(/ with /i, ' WITH ');
  if (!termSyntax.test(term) || /^(NONE|NOASSERTION|AND|OR|WITH)(?:$| )/i.test(term)) {
    return { error: 'invalidTerm' } as const;
  }
  if (entries.some((value) => value.toLowerCase() === term.toLowerCase())) return { error: 'duplicateTerm' } as const;
  if (entries.length >= 200) return { error: 'limit' } as const;
  return { entries: entries.concat(term) } as const;
}

export type LicenseDraft = {
  licensePolicyMode: LicenseMode;
  allowedLicenses: string[];
  deniedLicenses: string[];
  blockUnknownLicense: boolean;
  licenseExemptions: LicenseExemptionInput[];
};

export function licenseDraft(policy: SecurityPolicy): LicenseDraft {
  return {
    licensePolicyMode: policy.licensePolicyMode,
    allowedLicenses: policy.allowedLicenses ?? [],
    deniedLicenses: policy.deniedLicenses ?? [],
    blockUnknownLicense: policy.blockUnknownLicense,
    licenseExemptions: (policy.licenseExemptions ?? []).map(({ assetPath, expiresAt, licenseExpression, packageName, purl, reason }) => ({
      assetPath, expiresAt, licenseExpression, packageName, purl, reason,
    })),
  };
}

export function licenseChanges(saved: LicenseDraft, draft: LicenseDraft): LicensePolicyInput {
  const body: LicensePolicyInput = {};
  if (saved.licensePolicyMode !== draft.licensePolicyMode) body.licensePolicyMode = draft.licensePolicyMode;
  if (saved.blockUnknownLicense !== draft.blockUnknownLicense) body.blockUnknownLicense = draft.blockUnknownLicense;
  if (JSON.stringify(saved.allowedLicenses) !== JSON.stringify(draft.allowedLicenses)) body.allowedLicenses = draft.allowedLicenses;
  if (JSON.stringify(saved.deniedLicenses) !== JSON.stringify(draft.deniedLicenses)) body.deniedLicenses = draft.deniedLicenses;
  if (JSON.stringify(saved.licenseExemptions) !== JSON.stringify(draft.licenseExemptions)) body.licenseExemptions = draft.licenseExemptions;
  return body;
}

export function isActiveExemption(rule: LicenseExemptionInput, now: number) {
  return Date.parse(rule.expiresAt) > now;
}

export function exemptionInput(draft: LicenseExemptionInput) {
  const purl = draft.purl?.trim();
  const packageName = draft.packageName?.trim();
  const assetPath = draft.assetPath?.trim();
  const reason = draft.reason.trim();
  const expires = Date.parse(draft.expiresAt);
  if (!(purl || packageName || assetPath) || !reason || !Number.isFinite(expires)) {
    return { error: 'requiredExemption' } as const;
  }
  if (purl && !/^pkg:[^\s/]+\/\S+$/.test(purl)) return { error: 'invalidPurl' } as const;
  return { rule: { purl, packageName, assetPath, reason, expiresAt: new Date(expires).toISOString(),
    licenseExpression: draft.licenseExpression?.trim() || undefined } } as const;
}

export function componentLicenseOutcome(row: ComponentLicense, assessment: AssetLicenseAssessment): LicenseOutcome {
  const expression = row.isUnknown ? row.rawExpression : row.normalizedExpression;
  const violations = (assessment.violations ?? []).filter((violation) => matchesComponent(violation, row, expression));
  if (violations.some((violation) => !violation.exempted)) return assessment.mode === 'audit' ? 'audit_violation' : 'blocked';
  if (violations.length) return 'exempted';
  return row.isUnknown ? 'unknown' : 'pass';
}

function matchesComponent(v: LicenseViolation, row: ComponentLicense, expression: string) {
  return v.componentName === row.componentName && v.componentVersion === row.componentVersion &&
    v.purl === row.purl && v.licenseExpression === expression;
}
