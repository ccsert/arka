// @vitest-environment happy-dom
import { act, useState, type ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AssetLicenseAssessment, LicensePolicyInput, RepositoryLicenseCompliance } from '../../client/types.gen';
import { I18nProvider } from '../../lib/i18n';
import { AssetLicenseDetails } from './AssetLicenseDetails';
import { LicenseComplianceContent } from './LicenseCompliancePanel';
import { LicensePolicyEditor } from './LicensePolicySection';
import { licenseChanges, type LicenseDraft } from './licenseModel';

const original: LicenseDraft = {
  licensePolicyMode: 'off', allowedLicenses: [], deniedLicenses: [], blockUnknownLicense: false, licenseExemptions: [],
};

function PolicyFixture({ onSave }: { onSave: (value: LicensePolicyInput) => void }) {
  const [form, update] = useState(original);
  const changes = licenseChanges(original, form);
  return <LicensePolicyEditor form={form} readOnly={false} submitting={false} dirty={Object.keys(changes).length > 0}
    onChange={(value) => update((previous) => ({ ...previous, ...value }))} onSave={() => onSave(changes)} saveError={false} />;
}

let container: HTMLDivElement;
let root: Root;

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  localStorage.setItem('arka_locale', 'en-US');
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});

afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  localStorage.clear();
  vi.unstubAllGlobals();
});

async function render(node: ReactNode) {
  await act(async () => root.render(<MemoryRouter><I18nProvider>{node}</I18nProvider></MemoryRouter>));
}

function button(name: string, within: ParentNode = container) {
  const match = [...within.querySelectorAll<HTMLButtonElement>('button')].find((element) =>
    (element.getAttribute('aria-label') ?? element.textContent.trim()) === name);
  expect(match, name).toBeDefined();
  if (!match) throw new Error(`Missing button ${name}`);
  return match;
}

async function click(name: string, within?: ParentNode) {
  await act(async () => button(name, within).click());
}

async function fill(name: string, value: string) {
  const label = [...document.querySelectorAll('label')].find((item) => item.textContent.trim().replace(/\*$/, '') === name);
  const input = label?.control;
  if (!(input instanceof HTMLInputElement)) throw new Error(`Missing input ${name}`);
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

describe('license gate Console', () => {
  it('switches Off, Audit and Enforce and saves only the changed license fields', async () => {
    const save = vi.fn();
    await render(<PolicyFixture onSave={save} />);
    expect(button('Off').getAttribute('aria-pressed')).toBe('true');
    expect(button('Save license policy').disabled).toBe(true);
    await click('Audit');
    expect(button('Audit').getAttribute('aria-pressed')).toBe('true');
    expect(container.textContent).toContain('downloads continue');
    await click('Enforce');
    expect(container.textContent).toContain('HTTP 403');
    await click('Save license policy');
    expect(save).toHaveBeenCalledWith({ licensePolicyMode: 'enforce' });
  });

  it('adds and removes presets, accepts WITH terms and rejects case-insensitive duplicates', async () => {
    const save = vi.fn();
    await render(<PolicyFixture onSave={save} />);
    await click('Add preset GPL-3.0-only to Denied licenses');
    expect(button('Add preset GPL-3.0-only to Denied licenses').disabled).toBe(true);
    await click('Remove GPL-3.0-only');
    await click('Add preset MIT to Allowed licenses');
    const input = container.querySelector<HTMLInputElement>('input[aria-label="Add SPDX license to Allowed licenses"]');
    if (!input) throw new Error('Missing allowed licenses text input');
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, 'GPL-2.0-only with Classpath-exception-2.0');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    const addButton = input.parentElement?.parentElement?.parentElement?.querySelector<HTMLButtonElement>('button[aria-label="Add license"]');
    if (!addButton) throw new Error('Missing allowed licenses add button');
    await act(async () => addButton.click());
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, 'mit');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await act(async () => addButton.click());
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('already');
    await click('Save license policy');
    expect(save).toHaveBeenCalledWith({ allowedLicenses: ['MIT', 'GPL-2.0-only WITH Classpath-exception-2.0'] });
  });

  it('adds, shows, and removes an exemption in the license draft', async () => {
    const save = vi.fn();
    await render(<PolicyFixture onSave={save} />);
    await click('Add exemption');
    await fill('Package name', 'compat-bridge');
    await fill('Exemption reason', 'Vendor exception');
    await fill('Expires at (local time)', '2090-10-18T12:00');
    const dialog = document.querySelector('[role="dialog"]');
    if (!dialog) throw new Error('Missing exemption dialog');
    await click('Add exemption', dialog);
    expect(container.textContent).toContain('Vendor exception');
    expect(container.textContent).toContain('Active');
    await click('Save license policy');
    expect(save).toHaveBeenCalledWith({ licenseExemptions: [expect.objectContaining({ packageName: 'compat-bridge', reason: 'Vendor exception' })] });
    await click('Remove exemption Vendor exception');
    expect(container.textContent).toContain('No exemptions configured');
    expect(button('Save license policy').disabled).toBe(true);
  });

  it('renders scoped KPI values, normalized distribution, asset links and pagination', async () => {
    const next = vi.fn();
    const data: RepositoryLicenseCompliance = {
      assetCount: 8, scannedAssetCount: 8, unknownAssetCount: 2, unknownRate: 0.25,
      auditViolationCount: 3, blockedCount: 0, exemptedCount: 1, mode: 'audit', repoId: 'repo', policyRevision: 2,
      licenseDistribution: [{ assetCount: 5, licenseExpression: 'MIT' }],
      items: [{ assetId: 'asset', assetPath: 'path/a.tgz', sourceRepoId: 'member', sha256: 'sha',
        outcome: 'audit_violation', licenseExpressions: ['GPL-3.0-only'],
        violations: [{ componentName: 'bad-lib', componentVersion: '1', purl: 'pkg:npm/bad-lib@1',
          exempted: false, licenseExpression: 'GPL-3.0-only', reason: 'denied_license' }] }],
      total: 7,
    };
    await render(<LicenseComplianceContent data={data} repoId="repo" activeExemptions={2} filter="all" offset={0}
      busy={false} onFilter={vi.fn()} onOffset={next} />);
    expect(container.textContent).toContain('25%');
    expect(container.textContent).toContain('MIT');
    expect(container.textContent).toContain('GPL-3.0-only');
    expect(container.textContent).toContain('bad-lib');
    expect(container.textContent).toContain('Audit Violation');
    expect(container.querySelector('a')?.getAttribute('href')).toBe('/repositories/member?path=path%2Fa.tgz&licenseRepo=repo');
    await click('Next page');
    expect(next).toHaveBeenCalledWith(4);
  });

  it('renders and filters the asset’s normalized and raw component licenses', async () => {
    const assessment: AssetLicenseAssessment = {
      mode: 'enforce', outcome: 'blocked', hasEvidence: true, componentCount: 2, unknownRate: 0.5, unknownComponentCount: 1,
      licenseExpressions: ['GPL-3.0-only'],
      components: [
        { componentName: 'lib', componentVersion: '1', purl: 'pkg:npm/lib@1', rawExpression: 'gpl-3.0-only', normalizedExpression: 'GPL-3.0-only', isUnknown: false },
        { componentName: 'missing', componentVersion: '2', purl: '', rawExpression: 'NOASSERTION', normalizedExpression: '', isUnknown: true },
      ],
      violations: [{ componentName: 'lib', componentVersion: '1', purl: 'pkg:npm/lib@1', licenseExpression: 'GPL-3.0-only', exempted: false, reason: 'denied_license' }],
    };
    await render(<AssetLicenseDetails assessment={assessment} />);
    expect(container.textContent).toContain('pkg:npm/lib@1');
    expect(container.textContent).toContain('gpl-3.0-only');
    expect(container.textContent).toContain('GPL-3.0-only');
    await click('Violations only');
    expect(container.textContent).not.toContain('NOASSERTION');
    await click('Unknown licenses');
    expect(container.textContent).toContain('NOASSERTION');
    expect(container.textContent).not.toContain('pkg:npm/lib@1');
  });
});
