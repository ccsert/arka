import { expect, test, type Browser, type Page } from '@playwright/test';
import { mkdir } from 'node:fs/promises';
import { join } from 'node:path';
import type { LoginResponse, ProblemDetail, Repository, RepositoryLicenseCompliance, VulnerabilityScanList } from '../src/client/types.gen';

const legacy = 'legacy/codec-legacy-4.1.0.tgz';
const exempted = 'vendor/compat-bridge-1.6.2.tgz';
const dual = 'dist/cobalt-dual-2.8.0.tgz';
const unknown = 'optional/extension-native-0.9.1.tgz';

function component(name: string, version: string, license: string) {
  return { name, version, license, purl: `pkg:npm/${name}@${version}` };
}

const fixtures = [
  ['dist/cobalt-core-2.8.0.tgz', [component('cobalt-core', '2.8.0', 'MIT')]],
  ['dist/telemetry-runtime-3.4.1.tgz', [component('telemetry-runtime', '3.4.1', 'Apache-2.0')]],
  [dual, [component('cobalt-dual', '2.8.0', 'MIT OR GPL-3.0-only')]],
  [legacy, [
    component('codec-legacy', '4.1.0', 'gpl-3.0-only'),
    component('codec-utils', '1.2.2', 'mit'),
    component('codec-runtime', '2.6.0', 'Apache-2.0'),
    component('codec-extension', '0.4.0', 'NOASSERTION'),
  ]],
  [unknown, [component('extension-native', '0.9.1', 'NOASSERTION')]],
  [exempted, [component('compat-bridge', '1.6.2', 'GPL-3.0-only')]],
] as const;

async function authenticatedView(browser: Browser, options: {
  token: string;
  locale: 'zh-CN' | 'en-US';
  theme: 'dark' | 'light';
  width: number;
  height: number;
}) {
  const { token, locale, theme, width, height } = options;
  const context = await browser.newContext({ locale, colorScheme: theme, viewport: { width, height },
    deviceScaleFactor: 2, hasTouch: width < 600, isMobile: width < 600, reducedMotion: 'reduce' });
  await context.addInitScript(({ token, locale, theme }) => {
    localStorage.setItem('arka_session_token', token);
    localStorage.setItem('arka_locale', locale);
    localStorage.setItem('arka_theme', theme);
  }, { token, locale, theme });
  return { context, page: await context.newPage() };
}

async function openLicenses(page: Page, id: string, locale: 'zh-CN' | 'en-US') {
  await page.goto(`/repositories/${id}?tab=security`);
  await page.getByRole('tab', { name: locale === 'zh-CN' ? '许可证' : 'Licenses', exact: true }).click();
  await expect(page.getByTestId('license-policy-section')).toBeVisible();
}

async function savePolicy(page: Page, repoId: string) {
  const updated = page.waitForResponse((response) =>
    response.request().method() === 'PUT' &&
    new URL(response.url()).pathname === `/api/v1/repositories/${repoId}/security/license-policy`);
  await page.getByRole('button', { name: 'Save license policy' }).click();
  expect((await updated).status()).toBe(200);
  await expect(page.getByText('License policy saved', { exact: true }).last()).toBeVisible();
}

test('license policy audits, enforces and explains trusted SBOM evidence', async ({ request, browser, page }) => {
  const auth = await request.post('/api/v1/auth/login', { data: { username: 'admin', password: process.env.ARKA_CONSOLE_E2E_ADMIN_PASSWORD } });
  expect(auth.status()).toBe(200);
  const { token }: LoginResponse = await auth.json();
  const headers = { Authorization: `Bearer ${token}` };
  const created = await request.post('/api/v1/repositories', { headers, data: { name: 'cobalt-releases', format: 'raw', type: 'hosted' } });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  const policyPath = `/api/v1/repositories/${repo.id}/security`;
  for (const [assetPath, components] of fixtures) {
    const uploaded = await request.put(`/repository/${repo.name}/${assetPath}`, { headers, data: { components } });
    expect(uploaded.status()).toBe(201);
    const scan = await request.post(`${policyPath}/scans`, { headers, data: { assetPath, scanner: 'sidecar' } });
    expect(scan.status()).toBe(202);
  }
  await expect.poll(async () => {
    const response = await request.get(`${policyPath}/scans`, { headers });
    expect(response.status()).toBe(200);
    const body: VulnerabilityScanList = await response.json();
    return (body.items ?? []).filter((item) => item.status === 'completed' && item.scanner === 'sidecar').length;
  }, { timeout: 15_000 }).toBe(fixtures.length);

  await page.addInitScript((session) => {
    localStorage.setItem('arka_session_token', session);
    localStorage.setItem('arka_locale', 'en-US');
  }, token);
  await openLicenses(page, repo.id, 'en-US');
  await page.getByRole('tab', { name: /^Policy & Scans/ }).click();
  const cveSwitch = page.getByRole('switch', { name: /^Enable Download Quarantine/ });
  await cveSwitch.click();
  await page.getByRole('tab', { name: 'Licenses', exact: true }).click();
  const policy = page.getByTestId('license-policy-section');
  const overview = policy.getByRole('region', { name: 'License compliance' });
  await policy.getByRole('button', { name: 'Audit', exact: true }).click();
  await policy.getByRole('button', { name: 'Add preset GPL-3.0-only to Denied licenses' }).click();
  await policy.getByRole('button', { name: 'Add preset MIT to Allowed licenses' }).click();
  await policy.getByRole('button', { name: 'Add preset Apache-2.0 to Allowed licenses' }).click();
  await policy.getByRole('switch', { name: /^Flag unknown licenses/ }).click();
  await policy.getByRole('button', { name: 'Add exemption', exact: true }).click();
  const exemption = page.getByRole('dialog', { name: 'Add exemption' });
  await exemption.getByLabel('Package name', { exact: true }).fill('compat-bridge');
  await exemption.getByLabel('Exemption reason', { exact: false }).fill('Approved for vendor compatibility');
  await exemption.getByLabel('Expires at (local time)', { exact: false }).fill('2030-10-18T12:00');
  await exemption.getByRole('button', { name: 'Add exemption', exact: true }).click();
  await expect(policy.getByText('Unsaved changes', { exact: true })).toBeVisible();
  await savePolicy(page, repo.id);
  await page.getByRole('tab', { name: /^Policy & Scans/ }).click();
  await expect(cveSwitch).toBeChecked();
  await page.getByRole('tab', { name: 'Licenses', exact: true }).click();
  await expect(overview.getByText('Audit Violation', { exact: true }).first()).toBeVisible();
  await expect(overview.getByText('Exempted', { exact: true })).toBeVisible();
  await expect(overview.getByRole('link', { name: legacy })).toBeVisible();
  expect((await request.get(`/repository/${repo.name}/${legacy}`, { headers })).status()).toBe(200);

  await overview.getByRole('combobox', { name: 'Outcome' }).click();
  await page.getByRole('option', { name: 'All', exact: true }).click();
  await expect(overview.getByText('Pass', { exact: true }).first()).toBeVisible();
  await overview.getByRole('button', { name: 'Next page' }).click();
  await expect(overview.getByRole('link', { name: exempted })).toBeVisible();
  await overview.getByRole('combobox', { name: 'Outcome' }).click();
  await page.getByRole('option', { name: 'Needs attention', exact: true }).click();

  const screenshotPath = process.env.ARKA_CONSOLE_E2E_SCREENSHOTS;
  if (screenshotPath) await takeScreenshots(browser, token, repo.id, screenshotPath);

  await policy.getByRole('button', { name: 'Enforce', exact: true }).click();
  await savePolicy(page, repo.id);
  await expect(overview.getByText('Blocked', { exact: true }).first()).toBeVisible();
  const blocked = await request.get(`/repository/${repo.name}/${legacy}`, { headers });
  expect(blocked.status()).toBe(403);
  const problem: ProblemDetail = await blocked.json();
  expect(problem.licensePolicy).toMatchObject({ mode: 'enforce', violations: expect.arrayContaining([
    expect.objectContaining({ componentName: 'codec-legacy', licenseExpression: 'GPL-3.0-only', reason: 'denied_license' }),
  ]) });
  expect((await request.get(`/repository/${repo.name}/${dual}`, { headers })).status()).toBe(200);
  expect((await request.get(`/repository/${repo.name}/${exempted}`, { headers })).status()).toBe(200);
  const compliance = await request.get(`${policyPath}/license-compliance?outcome=all`, { headers });
  const summary: RepositoryLicenseCompliance = await compliance.json();
  expect(summary).toMatchObject({ scannedAssetCount: fixtures.length, unknownAssetCount: 2, blockedCount: 2, exemptedCount: 1 });
  expect(summary.items?.find((item) => item.assetPath === dual)).toMatchObject({
    outcome: 'pass', licenseExpressions: ['MIT OR GPL-3.0-only'],
  });

  await overview.getByRole('link', { name: legacy }).click();
  const details = page.getByRole('region', { name: 'Component licenses' });
  await expect(details.getByRole('rowheader', { name: /codec-legacy/ })).toBeVisible();
  await details.getByRole('button', { name: 'Violations only', exact: true }).click();
  await expect(details.getByRole('rowheader', { name: /codec-utils/ })).toHaveCount(0);
  await details.getByRole('button', { name: 'Unknown licenses', exact: true }).click();
  await expect(details.getByRole('rowheader', { name: /codec-extension/ })).toBeVisible();
  await expect(details.getByRole('rowheader', { name: /codec-legacy/ })).toHaveCount(0);
});

async function takeScreenshots(browser: Browser, token: string, repoId: string, directory: string) {
  await mkdir(directory, { recursive: true });
  for (const [locale, theme, width, height, name] of [
    ['zh-CN', 'dark', 1440, 900, '01-license-policy-audit-dark-zh.png'],
    ['en-US', 'light', 1440, 900, '02-license-policy-audit-light-en.png'],
    ['zh-CN', 'dark', 390, 844, '04-license-policy-mobile-390-dark.png'],
  ] as const) {
    const { context, page } = await authenticatedView(browser, { token, locale, theme, width, height });
    try {
      await openLicenses(page, repoId, locale);
      const policy = page.getByTestId('license-policy-section');
      await expect(policy.getByText('MIT OR GPL-3.0-only', { exact: true }).first()).toBeVisible();
      await expect(policy.getByRole('link', { name: legacy })).toBeVisible();
      if (width >= 1000) {
        await expect(policy.getByText('Approved for vendor compatibility')).toBeInViewport({ ratio: 1 });
        await expect(policy.getByText(locale === 'zh-CN' ? '包名' : 'Package name', { exact: true })).toBeInViewport({ ratio: 1 });
        await expect(policy.getByRole('link', { name: exempted })).toBeInViewport({ ratio: 1 });
        await assertLicenseTextContrast(policy);
      }
      await expect(page.locator('html')).toHaveAttribute('lang', locale);
      await expect(page.locator('html')).toHaveAttribute('data-theme', theme);
      await assertNoHorizontalOverflow(page);
      await page.screenshot({ path: join(directory, name), scale: 'device', animations: 'disabled' });
      if (name.startsWith('01')) {
        await policy.getByRole('link', { name: legacy }).click();
        const section = page.getByRole('region', { name: '组件许可证' });
        await expect(section.getByRole('rowheader', { name: /codec-legacy/ })).toBeVisible();
        await assertNoHorizontalOverflow(page);
        await page.screenshot({ path: join(directory, '03-asset-sbom-license-dark-zh.png'), scale: 'device', animations: 'disabled' });
      }
    } finally {
      await context.close();
    }
  }
}

async function assertNoHorizontalOverflow(page: Page) {
  await expect.poll(async () => page.evaluate(async () => {
    await document.fonts.ready;
    const root = document.documentElement;
    return root.scrollWidth <= root.clientWidth + 1 && [...document.querySelectorAll<HTMLElement>('[data-testid="license-policy-section"] section')]
      .every((section) => section.scrollWidth <= section.clientWidth + 1);
  })).toBe(true);
  expect(await page.evaluate(() => devicePixelRatio)).toBe(2);
}

async function assertLicenseTextContrast(policy: ReturnType<Page['getByTestId']>) {
  const belowAA = await policy.evaluate((element) => {
    const rgb = (value: string) => value.match(/[\d.]+/g)?.map(Number) ?? [];
    const background = (node: Element | null): number[] => {
      if (!node) return [255, 255, 255];
      const color = rgb(getComputedStyle(node).backgroundColor);
      const alpha = color[3] ?? 1;
      if (alpha === 1) return color.slice(0, 3);
      return background(node.parentElement).map((base, i) => (color[i] ?? 0) * alpha + base * (1 - alpha));
    };
    const luminance = (color: number[]) => [0.2126, 0.7152, 0.0722].reduce((sum, weight, index) => {
      const channel = (color[index] ?? 0) / 255;
      return sum + weight * (channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4);
    }, 0);
    return [...element.querySelectorAll('h2,h3,h4,dt,code,a')].flatMap((label) => {
      if (!label.getClientRects().length || !label.textContent?.trim()) return [];
      const fg = luminance(rgb(getComputedStyle(label).color));
      const bg = luminance(background(label));
      const ratio = (Math.max(fg, bg) + 0.05) / (Math.min(fg, bg) + 0.05);
      return ratio < 4.5 ? [`${label.textContent.trim()} (${ratio.toFixed(2)})`] : [];
    });
  });
  expect(belowAA).toEqual([]);
}
