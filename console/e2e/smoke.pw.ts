import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from '@playwright/test';
import type {
  AssetDetailResponse, AssetList, CurrentPrincipal, Grant, HealthResponse, LoginResponse, MigrationCutoverReadinessResponse,
  MigrationJob, MigrationPreflightResponse, Repository, User,
} from '../src/client/types.gen';
import nexusAssets from './nexus-assets.json' with { type: 'json' };

const adminPassword = process.env.ARKA_CONSOLE_E2E_ADMIN_PASSWORD!;
const nexusURL = process.env.ARKA_CONSOLE_E2E_NEXUS_URL!;
const nexusRepository = process.env.ARKA_CONSOLE_E2E_NEXUS_REPOSITORY || 'legacy-raw';

function sha256(value: Buffer | string) {
  return createHash('sha256').update(value).digest('hex');
}

function responseFor(page: Page, method: string, path: string | RegExp) {
  return page.waitForResponse((response) => {
    const pathname = new URL(response.url()).pathname;
    return response.request().method() === method && (typeof path === 'string' ? pathname === path : path.test(pathname));
  }, { timeout: 15_000 });
}

async function signIn(page: Page, username = 'admin', password = adminPassword) {
  await page.goto('/login');
  await page.getByLabel(/^Username\*?$/).fill(username);
  await page.getByLabel(/^Password\*?$/).fill(password);
  const login = responseFor(page, 'POST', '/api/v1/auth/login');
  const principal = responseFor(page, 'GET', '/api/v1/auth/me');
  await page.getByRole('button', { name: 'Sign In' }).click();
  const response = await login;
  expect(response.status()).toBe(200);
  const body: LoginResponse = await response.json();
  const me: CurrentPrincipal = await (await principal).json();
  expect(me).toMatchObject({ authenticated: true, username, authMethod: 'session' });
  await expect(page.getByRole('link', { name: 'Repositories', exact: true })).toBeVisible();
  return { Authorization: `Bearer ${body.token}` };
}

async function selectOption(page: Page, label: string, option: string | RegExp) {
  await page.getByRole('combobox', { name: label, exact: true }).click();
  await page.getByRole('option', { name: option, exact: true }).click();
}

async function openRepository(page: Page, name: string) {
  await page.getByRole('link', { name: 'Repositories', exact: true }).first().click();
  await page.getByRole('link', { name, exact: true }).click();
  await expect(page.getByRole('heading', { name, exact: true })).toBeVisible();
}

async function createRawRepository(page: Page, name: string) {
  await page.goto('/repositories');
  await page.getByRole('button', { name: 'New Repository', exact: true }).first().click();
  const dialog = page.getByRole('dialog');
  await selectOption(page, 'Package Format', 'Raw');
  await expect(dialog.getByRole('combobox', { name: 'Repository Type', exact: true })).toHaveText('Hosted');
  await dialog.getByLabel(/^Repository Name\*?$/).fill(name);
  const anonymousRead = dialog.getByRole('switch', { name: /^Allow Anonymous Read/ });
  if (await anonymousRead.isChecked()) await anonymousRead.click();
  await expect(anonymousRead).not.toBeChecked();
  const created = responseFor(page, 'POST', '/api/v1/repositories');
  await dialog.getByRole('button', { name: 'Create', exact: true }).click();
  const response = await created;
  expect(response.status()).toBe(201);
  const repo: Repository = await response.json();
  expect(repo).toMatchObject({ name, type: 'hosted', format: 'raw', anonymousRead: false });
  await expect(dialog).toBeHidden();
  await openRepository(page, name);
  return repo;
}

async function upload(page: Page, repo: Repository, path: string, content: Buffer) {
  const name = path.split('/').at(-1)!;
  const prefix = path.slice(0, -(name.length + 1));
  await page.getByRole('button', { name: 'Upload Asset', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: /Upload Artifact Files/ });
  if (prefix) await dialog.getByLabel('Target Path Prefix (optional)', { exact: true }).fill(prefix);
  const completed = dialog.getByText('Done', { exact: true });
  const alreadyCompleted = await completed.count();
  await dialog.locator('input[type=file]').setInputFiles({ name, mimeType: 'text/plain', buffer: content });
  const uploaded = responseFor(page, 'PUT', `/repository/${repo.name}/${path}`);
  await dialog.getByRole('button', { name: 'Upload (1)', exact: true }).click();
  expect((await uploaded).ok()).toBe(true);
  await expect(completed).toHaveCount(alreadyCompleted + 1);
  await dialog.getByRole('button', { name: 'Close', exact: true }).last().click();
  await expect(dialog).toBeHidden();
}

async function downloadAndCheck(page: Page, filename: string, checksum: string) {
  const download = page.waitForEvent('download', { timeout: 15_000 });
  await page.getByRole('link', { name: 'Download', exact: true }).click();
  const file = await download;
  expect(file.suggestedFilename()).toBe(filename);
  expect(sha256(await readFile((await file.path())!))).toBe(checksum);
}

test('Raw Hosted upload persists after reload and the downloaded bytes match SHA-256', async ({ page }) => {
  const headers = await signIn(page);
  const health = await page.request.get('/api/v1/health');
  expect(health.status()).toBe(200);
  const { version }: HealthResponse = await health.json();
  const expectedRuntimeVersion = process.env.ARKA_CONSOLE_E2E_EXPECT_VERSION;
  if (expectedRuntimeVersion) expect(version).toBe(expectedRuntimeVersion);
  await expect(page.getByTestId('registry-version')).toHaveText(
    version === 'dev' ? 'v1.0.0-rc.1' : `v${version.replace(/^v/, '')}`,
  );
  const repo = await createRawRepository(page, 'smoke-raw');
  const filename = 'console-smoke.txt';
  const content = Buffer.from('Arka Console browser smoke fixture\n');
  const hash = sha256(content);
  await upload(page, repo, filename, content);

  await page.reload();
  await expect(page.getByRole('tab', { name: 'Assets (1)', exact: true })).toBeVisible();
  await page.getByRole('button').filter({ has: page.getByText(filename, { exact: true }) }).click();
  await expect(page.getByText(hash, { exact: true })).toBeVisible();

  const stored = await page.request.get(`/api/v1/repositories/${repo.id}/assets/detail`, {
    headers, params: { path: filename },
  });
  expect(stored.status()).toBe(200);
  const detail: AssetDetailResponse = await stored.json();
  expect(detail.asset).toMatchObject({ path: filename, sizeBytes: content.length, sha256: hash });
  await downloadAndCheck(page, filename, hash);
});

test('a member can browse and download only the CSEL scope and cannot write or administer', async ({ page, browser }) => {
  await signIn(page);
  const repo = await createRawRepository(page, 'smoke-scoped-raw');
  const username = 'smoke-reader';
  const password = 'console-smoke-reader-password';
  const allowed = 'allowed/visible.txt';
  const restricted = 'restricted/hidden.txt';
  const visibleBytes = Buffer.from('member-readable bytes\n');
  await upload(page, repo, allowed, visibleBytes);
  await upload(page, repo, restricted, Buffer.from('restricted fixture bytes\n'));

  await page.getByRole('link', { name: 'Access & Tokens', exact: true }).click();
  await page.getByRole('tab', { name: /Platform Users/ }).click();
  await page.getByRole('button', { name: 'Create Platform User' }).click();
  const userDialog = page.getByRole('dialog', { name: 'Create Platform User' });
  await userDialog.getByLabel(/^Username\*?$/).fill(username);
  await userDialog.getByLabel(/^Password\*?$/).fill(password);
  const createdUser = responseFor(page, 'POST', '/api/v1/users');
  await userDialog.getByRole('button', { name: 'Create User', exact: true }).click();
  const userResult = await createdUser;
  expect(userResult.status()).toBe(201);
  const user: User = await userResult.json();
  expect(user).toMatchObject({ username, role: 'member' });
  await expect(userDialog).toBeHidden();
  await expect(page.getByRole('row').filter({ hasText: username })).toBeVisible();

  await page.getByRole('tab', { name: /Content Selectors/ }).click();
  const selectorName = 'smoke-allowed-only';
  await page.getByRole('button', { name: 'New Content Selector', exact: true }).first().click();
  const selectorDialog = page.getByRole('dialog', { name: 'New Content Selector' });
  await selectorDialog.getByLabel(/^Selector Name\*?$/).fill(selectorName);
  await selectorDialog.getByLabel(/^Portable CSEL Expression\*?$/).fill('format == "raw" and path =^ "/allowed/"');
  const createdSelector = responseFor(page, 'POST', '/api/v1/security/content-selectors');
  await selectorDialog.getByRole('button', { name: 'Create', exact: true }).click();
  const selectorResult = await createdSelector;
  expect(selectorResult.status()).toBe(201);
  const { id: selectorId } = await selectorResult.json();
  await expect(selectorDialog).toBeHidden();

  await openRepository(page, repo.name);
  await page.getByRole('tab', { name: 'Access & Settings' }).click();
  await selectOption(page, 'User', /^smoke-reader\b/);
  await selectOption(page, 'Content Selector (optional)', /^smoke-allowed-only\b/);
  await expect(page.getByRole('combobox', { name: 'Permission', exact: true })).toHaveText('Read');
  const granted = responseFor(page, 'PUT', `/api/v1/repositories/${repo.id}/grants`);
  await page.getByRole('button', { name: 'Grant Access', exact: true }).click();
  const grantResult = await granted;
  expect(grantResult.ok()).toBe(true);
  const grant: Grant = await grantResult.json();
  expect(grant).toMatchObject({ userId: user.id, selectorId, permission: 'read' });

  const context = await browser.newContext({ baseURL: process.env.ARKA_CONSOLE_E2E_URL, locale: 'en-US' });
  try {
    const member = await context.newPage();
    const headers = await signIn(member, username, password);
    await openRepository(member, repo.name);
    await expect(member.getByRole('link', { name: 'Migrations & Sync' })).toHaveCount(0);
    await expect(member.getByRole('tab', { name: 'Access & Settings' })).toHaveCount(0);
    await expect(member.getByRole('button', { name: 'Upload Asset', exact: true })).toHaveCount(0);
    await expect(member.getByRole('button', { name: /^allowed\b/ })).toBeVisible();
    await expect(member.getByRole('button', { name: /^restricted\b/ })).toHaveCount(0);
    await member.getByRole('button').filter({ has: member.getByText('visible.txt', { exact: true }) }).click();
    await downloadAndCheck(member, 'visible.txt', sha256(visibleBytes));

    const list = await member.request.get(`/api/v1/repositories/${repo.id}/assets`, { headers });
    expect(list.status()).toBe(200);
    const assets: AssetList = await list.json();
    expect(assets.items?.map((asset) => asset.path)).toEqual([allowed]);
    expect((await member.request.get(`/repository/${repo.name}/${restricted}`, { headers })).status()).toBe(403);
    expect((await member.request.put(`/repository/${repo.name}/allowed/new.txt`, { headers, data: 'denied' })).status()).toBe(403);

    await member.goto('/migrations');
    await expect(member.getByText('Administrator Access Required', { exact: true })).toBeVisible();
    expect((await member.request.get('/api/v1/migrations/sources', { headers })).status()).toBe(403);
    expect((await member.request.get('/api/v1/users', { headers })).status()).toBe(403);
  } finally {
    await context.close();
  }
});

test('Nexus 3 preflight and cutover sync import inventory that can be downloaded', async ({ page }) => {
  const headers = await signIn(page);
  const target = await createRawRepository(page, 'smoke-nexus-target');
  const sourceName = 'Nexus Browser Smoke';
  await page.getByRole('link', { name: 'Migrations & Sync', exact: true }).click();
  await page.getByRole('button', { name: 'Add Source', exact: true }).first().click();
  const sourceDialog = page.getByRole('dialog', { name: 'Add Migration Source' });
  await sourceDialog.getByLabel(/^Source Name\*?$/).fill(sourceName);
  await sourceDialog.getByLabel(/^Base URL\*?$/).fill(nexusURL);
  await sourceDialog.getByLabel('Username (optional)', { exact: true }).fill(process.env.ARKA_CONSOLE_E2E_NEXUS_USER ?? '');
  await sourceDialog.getByLabel('Password / Token (optional)', { exact: true }).fill(process.env.ARKA_CONSOLE_E2E_NEXUS_PASSWORD ?? '');
  const created = responseFor(page, 'POST', '/api/v1/migrations/sources');
  await sourceDialog.getByRole('button', { name: 'Add Source', exact: true }).click();
  expect((await created).status()).toBe(201);
  await expect(sourceDialog).toBeHidden();

  const preflight = responseFor(page, 'POST', /^\/api\/v1\/migrations\/sources\/[^/]+\/preflight$/);
  await page.getByRole('button', { name: 'Preflight', exact: true }).click();
  const checked = await preflight;
  expect(checked.status()).toBe(200);
  const report: MigrationPreflightResponse = await checked.json();
  expect(report).toMatchObject({ reachable: true, repositoriesReadable: true, securityApiReadable: true, version: expect.stringMatching(/^3\.76\.1/) });
  await expect(page.getByText(`Source Preflight Report · ${sourceName}`, { exact: true })).toBeVisible();
  await expect(page.getByText('Reachable', { exact: true })).toBeVisible();

  await page.getByRole('button', { name: 'New Migration Job', exact: true }).click();
  const jobDialog = page.getByRole('dialog', { name: 'Start Migration / Cutover Job' });
  await selectOption(page, 'Migration Source', `${sourceName} (nexus3)`);
  await selectOption(page, 'Source Repository', `${nexusRepository} (raw → raw)`);
  await selectOption(page, 'Target Hosted Repository', `${target.name} (raw)`);
  const cutover = jobDialog.getByRole('switch', { name: /^Enable Cutover Reconciliation/ });
  if (!(await cutover.isChecked())) await cutover.click();
  await expect(cutover).toBeChecked();
  const started = responseFor(page, 'POST', '/api/v1/migrations/jobs');
  await jobDialog.getByRole('button', { name: 'Start Migration Job' }).click();
  const jobResult = await started;
  expect(jobResult.status()).toBe(202);
  expect(jobResult.request().postDataJSON()).toMatchObject({ cutover: true });
  const job: MigrationJob = await jobResult.json();
  await expect(jobDialog).toBeHidden();
  const row = page.getByRole('row').filter({ hasText: target.name });
  await expect(row.getByText('Completed', { exact: true })).toBeVisible();
  await expect(row.getByText(`Imported ${nexusAssets.length} · Skipped 0 · Failed 0 / Total ${nexusAssets.length}`)).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Nexus 3 Cutover Readiness & Reconciliation' })).toBeVisible();

  const jobPath = `/api/v1/migrations/jobs/${job.id}`;
  const readiness = await page.request.get(`${jobPath}/cutover-readiness`, { headers });
  expect(readiness.status()).toBe(200);
  const status: MigrationCutoverReadinessResponse = await readiness.json();
  expect(status.items).toEqual([expect.objectContaining({ sourceRepository: nexusRepository, jobId: job.id, watermark: expect.any(String) })]);
  await expect(page.getByRole('button', { name: 'Cutover Readiness', exact: true })).toBeVisible();
  const initialJob = await page.request.get(jobPath, { headers });
  expect(initialJob.status()).toBe(200);
  const beforeSync: MigrationJob = await initialJob.json();
  const accepted = responseFor(page, 'POST', `${jobPath}/sync`);
  const syncButton = page.getByRole('button', { name: 'Incremental Sync', exact: true });
  await syncButton.click();
  expect((await accepted).status()).toBe(202);
  await expect.poll(async () => {
    const current = await page.request.get(jobPath, { headers });
    expect(current.status()).toBe(200);
    const state: MigrationJob = await current.json();
    return state.status === 'completed' && !!state.completedAt && state.completedAt !== beforeSync.completedAt;
  }).toBe(true);
  await expect(syncButton).toBeEnabled();
  await expect(row.getByText('Completed', { exact: true })).toBeVisible();

  const imported = await page.request.get(`/api/v1/repositories/${target.id}/assets`, { headers });
  expect(imported.status()).toBe(200);
  const assets: AssetList = await imported.json();
  expect(assets.total).toBe(nexusAssets.length);
  expect(assets.items).toEqual(expect.arrayContaining(nexusAssets.map(({ path, content }) =>
    expect.objectContaining({ path, sha256: sha256(content) }),
  )));

  await openRepository(page, target.name);
  await expect(page.getByRole('tab', { name: `Assets (${nexusAssets.length})`, exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'List', exact: true }).click();
  for (const { path, content } of nexusAssets) {
    await page.getByRole('button').filter({ has: page.getByText(path, { exact: true }) }).click();
    await downloadAndCheck(page, path.split('/').at(-1)!, sha256(content));
  }
});
