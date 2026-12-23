import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from '@playwright/test';
import type {
  AssetDetailResponse, AssetList, CreateApiTokenResponse, CurrentPrincipal, Grant, HealthResponse, LoginResponse, MigrationCutoverReadinessResponse,
  MigrationJob, MigrationPreflightResponse, Repository, User,
} from '../src/client/types.gen';
import consolePackage from '../package.json' with { type: 'json' };
import nexusAssets from './nexus-assets.json' with { type: 'json' };

const adminPassword = process.env.ARKA_CONSOLE_E2E_ADMIN_PASSWORD!;
const nexusURL = process.env.ARKA_CONSOLE_E2E_NEXUS_URL!;
const nexusRepository = process.env.ARKA_CONSOLE_E2E_NEXUS_REPOSITORY || 'legacy-raw';

const browserSizes = [[1728, 960, 'light'], [1280, 800, 'dark'], [390, 844, 'light']] as const;

async function setBrowserSize(page: Page, [width, height, theme]: typeof browserSizes[number]) {
  await page.setViewportSize({ width, height });
  await page.evaluate((mode) => {
    localStorage.setItem('arka_locale', 'zh-CN');
    localStorage.setItem('arka_theme', mode);
  }, theme);
  return width === 390 ? 'mobile' : theme;
}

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
  await expect(dialog.getByRole('radio', { name: /Disable Redeploy/ })).toBeChecked();
  await expect(anonymousRead).not.toBeChecked();
  const created = responseFor(page, 'POST', '/api/v1/repositories');
  await dialog.getByRole('button', { name: 'Create', exact: true }).click();
  const response = await created;
  expect(response.status()).toBe(201);
  const repo: Repository = await response.json();
  expect(repo).toMatchObject({ name, type: 'hosted', format: 'raw', anonymousRead: false, writePolicy: 'allow_once' });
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

test('repository defaults reset after discarding a public draft', async ({ page }, testInfo) => {
  await signIn(page);
  await page.goto('/repositories');
  const open = page.getByRole('button', { name: 'New Repository', exact: true }).first();
  const dialog = page.getByRole('dialog');
  await open.click();
  await selectOption(page, 'Package Format', 'Raw');
  const publicRead = dialog.getByRole('switch', { name: /^Allow Anonymous Read/ });
  await publicRead.click();
  await expect(publicRead).toBeChecked();
  await dialog.getByRole('radio', { name: /Allow Redeploy/ }).click();
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(dialog).toBeHidden();
  await open.click();
  await selectOption(page, 'Package Format', 'Raw');
  await expect(publicRead).not.toBeChecked();
  await expect(dialog.getByRole('radio', { name: /Disable Redeploy/ })).toBeChecked();
  await dialog.screenshot({ path: testInfo.outputPath('repository-defaults.png') });
});

test('Raw Hosted upload persists after reload and the downloaded bytes match SHA-256', async ({ page }) => {
  const headers = await signIn(page);
  const health = await page.request.get('/api/v1/health');
  expect(health.status()).toBe(200);
  const { version }: HealthResponse = await health.json();
  const expectedRuntimeVersion = process.env.ARKA_CONSOLE_E2E_EXPECT_VERSION;
  if (expectedRuntimeVersion) expect(version).toBe(expectedRuntimeVersion);
  await expect(page.getByTestId('registry-version')).toHaveText(
    version === 'dev' ? `v${consolePackage.version}` : `v${version.replace(/^v/, '')}`,
  );
  const repo = await createRawRepository(page, 'smoke-raw');
  const filename = 'console-smoke.txt';
  const content = Buffer.from('Arka Console browser smoke fixture\n');
  const hash = sha256(content);
  await upload(page, repo, filename, content);
  const fileURL = `/repository/${repo.name}/${filename}`;
  expect((await page.request.get(fileURL)).status()).toBe(401);
  expect((await page.request.put(fileURL, { headers, data: 'overwrite' })).status()).toBe(409);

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

test('a member can browse and download only the CSEL scope and cannot write or administer', async ({ page, browser }, testInfo) => {
  const adminHeaders = await signIn(page);
  const repo = await createRawRepository(page, 'smoke-scoped-raw');
  const username = 'smoke-reader';
  const password = 'console-smoke-reader-password';
  const allowed = 'allowed/visible.txt';
  const restricted = 'restricted/hidden.txt';
  const visibleBytes = Buffer.from('member-readable bytes\n');
  await upload(page, repo, allowed, visibleBytes);
  await upload(page, repo, restricted, Buffer.from('restricted fixture bytes\n'));

  const targetResult = await page.request.post('/api/v1/repositories', {
    headers: adminHeaders,
    data: { name: 'smoke-promo-target', format: 'raw', type: 'hosted', anonymousRead: false },
  });
  expect(targetResult.status()).toBe(201);
  const target: Repository = await targetResult.json();
  const buildResult = await page.request.post('/api/v1/builds', {
    headers: adminHeaders,
    data: {
      name: 'scope-build', number: '1', status: 'success',
      artifacts: [{ repositoryId: repo.id, path: allowed, sha256: sha256(visibleBytes) }],
    },
  });
  expect(buildResult.status()).toBe(201);
  const buildURL = `/api/v1/builds/${(await buildResult.json()).id}`;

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
    const overview = await member.request.get('/api/v1/overview', { headers });
    expect(overview.status()).toBe(200);
    expect(await overview.json()).toMatchObject({
      scoped: true, repositories: 1, assets: 1, uniqueBlobs: 1, totalBytes: visibleBytes.length,
    });
    await member.goto('/');
    await expect(member.getByText('Readable repositories', { exact: true })).toBeVisible();
    await expect(member.getByText('Partial access', { exact: true })).toBeVisible();
    await member.screenshot({ path: testInfo.outputPath('member-overview.png') });
    await openRepository(member, repo.name);
    await expect(member.getByText('Partial access', { exact: true })).toBeVisible();
    await expect(member.getByRole('link', { name: 'Migrations & Sync' })).toHaveCount(0);
    await expect(member.getByRole('tab', { name: 'Access & Settings' })).toHaveCount(0);
    await expect(member.getByRole('button', { name: 'Upload Asset', exact: true })).toHaveCount(0);
    await expect(member.getByRole('button', { name: /^allowed\b/ })).toBeVisible();
    await expect(member.getByRole('button', { name: /^restricted\b/ })).toHaveCount(0);
    await member.getByRole('button').filter({ has: member.getByText('visible.txt', { exact: true }) }).click();
    await downloadAndCheck(member, 'visible.txt', sha256(visibleBytes));
    await expect(member.getByRole('button', { name: 'Explain a file' })).toHaveCount(0);

    await member.goto(`/repositories/${repo.id}?tab=html`);
    const directory = member.getByRole('table', { name: 'HTML View' });
    await expect(directory.getByRole('link', { name: 'allowed/' })).toBeVisible();
    await expect(directory).not.toContainText('restricted');
    await directory.getByRole('link', { name: 'allowed/' }).click();
    const popup = member.waitForEvent('popup');
    await member.getByRole('link', { name: 'Open standalone index' }).click();
    const privateIndex = await popup;
    await expect(privateIndex.getByRole('link', { name: 'visible.txt' })).toBeVisible();
    expect(new URL(privateIndex.url()).pathname).toBe('/directory/' + repo.id);
    expect([...new URL(privateIndex.url()).searchParams.keys()]).toEqual(['tab', 'dir']);
    await privateIndex.reload();
    const standaloneDownload = privateIndex.waitForEvent('download');
    await privateIndex.getByRole('link', { name: 'visible.txt' }).click();
    expect(sha256(await readFile(await (await standaloneDownload).path()))).toBe(sha256(visibleBytes));
    await privateIndex.getByRole('link', { name: 'Parent directory' }).click();
    await expect(privateIndex.getByRole('link', { name: 'Parent directory' })).toHaveCount(0);
    await expect(privateIndex.getByRole('link', { name: 'allowed/' })).toBeVisible();
    await expect(privateIndex.locator('main')).not.toContainText('restricted');
    await privateIndex.screenshot({ path: testInfo.outputPath('private-directory.png') });
    await privateIndex.close();
    await member.reload();
    await directory.getByRole('link', { name: 'visible.txt' }).click();
    await downloadAndCheck(member, 'visible.txt', sha256(visibleBytes));
    await member.goBack();
    await directory.getByRole('link', { name: 'Parent directory' }).click();
    await expect(directory.getByRole('link', { name: 'allowed/' })).toBeVisible();

    const list = await member.request.get(`/api/v1/repositories/${repo.id}/assets`, { headers });
    expect(list.status()).toBe(200);
    const assets: AssetList = await list.json();
    expect(assets.items?.map((asset) => asset.path)).toEqual([allowed]);
    expect((await member.request.get(`/repository/${repo.name}/${restricted}`, { headers })).status()).toBe(403);
    expect((await member.request.put(`/repository/${repo.name}/allowed/new.txt`, { headers, data: 'denied' })).status()).toBe(403);

    const standalone = '/browse/' + repo.name + '/';
    expect((await member.request.get(standalone)).status()).toBe(401);
    const index = await member.request.get(standalone, { headers });
    expect(index.status()).toBe(200);
    const body = await index.text();
    expect(body).toContain('allowed/');
    expect(body).not.toContain('restricted');
    expect(await (await member.request.get(standalone + 'restricted/', { headers })).text()).not.toContain('hidden.txt');
    for (const dir of ['allowed', 'restricted']) {
      expect((await page.request.put('/repository/' + repo.name + '/' + dir + '/report.htm', {
        headers: adminHeaders, data: '<h1>' + dir + ' results</h1>',
      })).status()).toBe(201);
      const endpoint = '/api/v1/repositories/' + repo.id + '/assets/html-report?path=' + dir + '/report.htm';
      expect((await member.request.get(endpoint, { headers })).status()).toBe(dir === 'allowed' ? 200 : 403);
      expect((await member.request.get(standalone + dir + '/?report=report.htm', { headers })).status()).toBe(dir === 'allowed' ? 200 : 403);
    }
    await member.goto('/repositories/' + repo.id + '?tab=html&dir=allowed%2F');
    await member.getByRole('button', { name: 'Preview report' }).click();
    await expect(member.frameLocator('iframe').getByRole('heading')).toHaveText('allowed results');
    await member.keyboard.press('Escape');

    const promote = member.getByRole('button', { name: 'Promote build' });
    const remove = member.getByRole('button', { name: 'Delete build' });
    await member.goto('/builds');
    await expect(member.getByRole('link', { name: allowed })).toBeVisible();
    await expect(promote).toHaveCount(0);
    await expect(remove).toHaveCount(0);
    expect((await member.request.delete(buildURL, { headers })).status()).toBe(403);
    const preview = { sourceRepositoryId: repo.id, targetRepositoryId: target.id, dryRun: true, enforcePolicyGate: true };
    expect((await member.request.post(`${buildURL}/promote`, { headers, data: preview })).status()).toBe(403);
    await page.goto('/builds');
    await expect(page.getByRole('button', { name: 'Promote build' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Delete build' })).toBeVisible();
    const targetGrant = await page.request.put(`/api/v1/repositories/${target.id}/grants`, {
      headers: adminHeaders, data: { userId: user.id, permission: 'write', pathPrefix: 'allowed/' },
    });
    expect(targetGrant.ok()).toBe(true);
    await member.reload();
    await expect(promote).toBeVisible();
    await expect(remove).toHaveCount(0);
    await member.getByRole('button', { name: 'System Theme', exact: true }).click();
    await member.getByRole('button', { name: 'Light Theme', exact: true }).click();
    await member.getByRole('button', { name: '切换为简体中文' }).click();
    await member.getByRole('button', { name: '晋级制品' }).click();
    await expect(member.getByRole('dialog')).toContainText(target.name);
    const planned = responseFor(member, 'POST', `${buildURL}/promote`);
    await member.getByRole('button', { name: 'Dry-Run 预演' }).click();
    expect(await (await planned).json()).toMatchObject({ status: 'planned', promotedPaths: [allowed] });
    await expect(member.getByText('预演通过，可执行晋级')).toBeVisible();
    await member.screenshot({ path: testInfo.outputPath('member-promotion.png') });
    await member.keyboard.press('Escape');
    await member.getByRole('button', { name: 'Switch to English', exact: true }).click();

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
    const file = page.getByRole('button', { name: path, exact: true });
    const filename = path.split('/').at(-1)!;
    await expect(file.getByText(filename, { exact: true })).toBeVisible();
    await expect(file).toContainText(path.slice(0, -filename.length));
    await file.click();
    await expect(file).toHaveAttribute('aria-current', 'true');
    await downloadAndCheck(page, filename, sha256(content));
  }
});

test('OCI bulk deletion previews exact digests, rejects a moved tag, and preserves another tag on the same digest', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const name = 'smoke-oci-batch';
  const created = await page.request.post('/api/v1/repositories', { headers, data: { name, format: 'oci', type: 'hosted' } });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  const prefix = '/v2/' + name + '/test/service/manifests/';
  const layer = 'sha256:' + sha256('demo layer');
  const original = JSON.stringify({ schemaVersion: 2, layers: [{ digest: layer, size: 10, mediaType: 'application/vnd.oci.image.layer.v1.tar' }] });
  const repushed = '{"schemaVersion":2,"annotations":{"fixture":"new"}}';
  const put = async (tag: string, data: string) => {
    const res = await page.request.put(prefix + tag, { headers: { ...headers, 'Content-Type': 'application/vnd.oci.image.manifest.v1+json' }, data });
    expect(res.status()).toBe(201);
  };
  for (const tag of ['ci-one', 'ci-two', 'stable']) await put(tag, original);
  const index = await page.request.get('/browse/' + name + '/manifests/tags/test/service/', { headers });
  expect(index.status()).toBe(200);
  const listing = await index.text();
  for (const tag of ['ci-one', 'ci-two', 'stable']) expect(listing).toContain('href="' + prefix + tag + '"');
  for (const size of browserSizes) {
    const mode = await setBrowserSize(page, size);
    await page.goto('/repositories/' + repo.id + '?view=images&path=manifests%2Ftags%2Ftest%2Fservice%2Fstable');
    for (const name of ['test/service', 'stable']) {
      const active = page.getByRole('button', { name, exact: true });
      await expect(active).toHaveAttribute('aria-pressed', 'true');
      await expect(active).toBeInViewport({ ratio: 0.99 });
    }
    await expect(page.getByRole('heading', { name: 'stable', exact: true })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath(mode + '-oci-images.png'), animations: 'disabled' });
  }
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.evaluate(() => localStorage.setItem('arka_locale', 'en-US'));
  await page.goto('/repositories/' + repo.id + '?view=images');
  await page.getByRole('button', { name: 'test/service', exact: true }).click();
  await page.getByRole('button', { name: 'Select tags', exact: true }).click();
  for (const tag of ['ci-one', 'ci-two']) await page.getByRole('button', { name: 'Select tag ' + tag, exact: true }).click();
  let dialog = page.getByRole('dialog', { name: 'Review tags to delete' });
  const review = async () => {
    await page.getByRole('button', { name: 'Preview (2)', exact: true }).click();
    dialog = page.getByRole('dialog', { name: 'Review tags to delete' });
    await expect(dialog.getByText('sha256:' + sha256(original), { exact: true }).first()).toBeVisible();
    const confirm = dialog.getByRole('button', { name: 'Delete 2 tags', exact: true });
    await expect(confirm).toBeDisabled();
    await dialog.getByRole('textbox').fill('test/service');
    await dialog.getByRole('switch', { name: /checked the tags/ }).click();
    await expect(confirm).toBeEnabled();
    return confirm;
  };
  const firstReview = await review();
  await expect(dialog.getByText(/Unselected tags with this digest · 1/)).toHaveCount(2);
  await dialog.getByText('Direct references · Manifests 0 · Layers 1 · Other blobs 0').first().click();
  await expect(dialog.getByText(layer, { exact: true }).first()).toBeVisible();
  await firstReview.press('Escape');
  await expect(page.getByRole('button', { name: 'Preview (2)', exact: true })).toBeFocused();
  const confirm = await review();
  await put('ci-two', repushed);
  const conflict = responseFor(page, 'POST', /named-references\/delete$/);
  await confirm.click();
  expect((await conflict).status()).toBe(409);
  await expect(dialog.getByText(/Nothing in this batch was deleted/)).toBeVisible();
  expect((await page.request.head(prefix + 'ci-one', { headers })).status()).toBe(200);
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
  const confirmed = await review();
  await expect(dialog.getByText('sha256:' + sha256(repushed), { exact: true })).toBeVisible();
  const success = responseFor(page, 'POST', /named-references\/delete$/);
  await confirmed.click();
  expect((await success).status()).toBe(204);
  await expect(page.getByText('Deleted 2 tags', { exact: true })).toBeVisible();
  for (const tag of ['ci-one', 'ci-two']) expect((await page.request.head(prefix + tag, { headers })).status()).toBe(404);
  expect((await page.request.head(prefix + 'stable', { headers })).status()).toBe(200);
});

test('retention groups show preview reasons and never execute a disabled policy', async ({ page }) => {
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'smoke-cleanup-rules');
  for (const path of ['logs/one.log', 'logs/protect.log', 'other/two.tmp', 'other/keep.txt']) {
    expect((await page.request.put('/repository/' + repo.name + '/' + path, { headers, data: path })).status()).toBe(201);
  }
  const response = await page.request.put('/api/v1/repositories/' + repo.id + '/retention', {
    headers, data: { enabled: false, maxAgeDays: 0, keepLastVersions: 0, pathPrefix: 'logs/', includeRegex: '[.]log$', excludeRegex: 'protect', rules: [{ pathPrefix: 'other/', includeRegex: '[.]tmp$' }] },
  });
  expect(response.status()).toBe(200);
  await page.goto('/repositories/' + repo.id + '?tab=retention');
  await expect(page.getByRole('group', { name: 'Cleanup group 2' })).toBeVisible();
  const add = page.getByRole('button', { name: 'Add cleanup group', exact: true });
  await add.click();
  await expect(page.getByRole('group', { name: 'Cleanup group 3' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeDisabled();
  await page.getByRole('group', { name: 'Cleanup group 3' }).getByRole('button', { name: 'Remove group' }).click();
  await page.getByRole('button', { name: 'Dry-Run Sweep', exact: true }).click();
  const result = page.getByTestId('retention-run-result');
  await expect(result.getByText('Matches cleanup groups 1', { exact: true })).toBeVisible();
  await expect(result.getByText('Matches cleanup groups 2', { exact: true })).toBeVisible();
  await expect(result.getByText('logs/protect.log')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Execute Cleanup', exact: true })).toBeDisabled();
  expect((await page.request.get('/repository/' + repo.name + '/logs/one.log', { headers })).status()).toBe(200);
});

test('publish and bind two independent retention policies then inspect their combined preview', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'smoke-library');
  for (const dir of ['ci', 'release']) {
    for (const file of ['old', 'new']) {
      const path = dir + '/' + file;
      expect((await page.request.put('/repository/' + repo.name + '/' + path, { headers, data: path })).status()).toBe(201);
    }
  }
  await page.getByRole('link', { name: 'Retention policies', exact: true }).click();
  const dialog = page.getByRole('dialog');
  for (const dir of ['ci', 'release']) {
    await page.getByRole('button', { name: 'New policy', exact: true }).click();
    await dialog.getByLabel('Policy name').fill(dir + ' builds');
    await dialog.getByLabel('Directory prefix').fill(dir);
    await dialog.getByRole('spinbutton').first().fill('1');
    await dialog.getByRole('spinbutton').last().fill('0');
    await dialog.getByRole('button', { name: 'Publish v1' }).click();
    const policy = page.locator('section').filter({ has: page.getByRole('heading', { name: dir + ' builds', exact: true }) });
    await policy.getByRole('button', { name: 'Bind repositories' }).click();
    await dialog.getByRole('switch', { name: /smoke-library/ }).click();
    await dialog.getByRole('button', { name: 'Bind repositories (1)' }).click();
    await expect(policy.getByRole('link', { name: repo.name })).toBeVisible();
  }
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await expect(page.getByRole('heading', { name: '留存策略库' })).toBeVisible();
  await expect(page.getByText('Created successfully', { exact: true })).toHaveCount(0);
  await page.screenshot({ path: testInfo.outputPath('library.png') });
  await page.getByRole('button', { name: 'Switch to English' }).click();
  await page.getByRole('link', { name: repo.name, exact: true }).first().click();
  const configure = page.getByRole('button', { name: 'Configure daily cleanup' });
  await expect(configure).toBeDisabled();
  await page.getByRole('button', { name: 'Dry-Run Sweep' }).click();
  const result = page.getByTestId('retention-run-result');
  for (const dir of ['ci', 'release']) {
    await expect(result).toContainText(dir + '/old');
    await expect(result).not.toContainText(dir + '/new');
    await expect(result).toContainText('Selected by ' + dir + ' builds');
  }
  await expect(page.getByRole('button', { name: 'Execute Cleanup' })).toBeEnabled();
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await expect(result).toContainText('命中策略 ci builds');
  await page.screenshot({ path: testInfo.outputPath('merged-preview.png') });
  await page.getByRole('button', { name: '设置每日清理' }).click();
  await expect(dialog).toContainText('当前清单超限');
  await expect(dialog.getByRole('combobox', { name: '超出任一上限时' })).toContainText('拦截并暂停');
  const enable = dialog.getByRole('button', { name: '启用每日清理' });
  await expect(enable).toBeDisabled();
  await dialog.getByRole('spinbutton').last().fill('50');
  await expect(dialog).toContainText('当前清单未超限');
  await dialog.getByRole('spinbutton').last().fill('10');
  const live = process.env.ARKA_CONSOLE_E2E_DAILY === '1';
  const zone = new Date().getUTCMinutes() < 40 ? 'UTC' : 'Asia/Colombo';
  const hour = Number(new Intl.DateTimeFormat('en-GB', { timeZone: zone, hour: 'numeric', hourCycle: 'h23' }).format(new Date()));
  const start = (hour + (live ? 0 : 2)) % 24;
  const hh = (n: number) => String(n % 24).padStart(2, '0') + ':00';
  await selectOption(page, '时区', zone);
  await selectOption(page, '每日执行窗口', hh(start) + ' – ' + hh(start + 1));
  await dialog.getByRole('switch').click();
  await expect(enable).toBeEnabled();
  await page.screenshot({ path: testInfo.outputPath('daily.png'), animations: 'disabled' });
  const endpoint = '/api/v1/repositories/' + repo.id + '/retention';
  const saved = responseFor(page, 'PUT', endpoint + '/schedule');
  await enable.click();
  expect(await (await saved).json()).toMatchObject({ schedule: { zone, hour: start, maxPercent: 10, pauseOnBlock: true } });
  await page.reload();
  if (live) {
    test.setTimeout(120_000);
    await expect.poll(async () => (await (await page.request.get(endpoint + '/history', { headers })).json()).total,
      { timeout: 85_000, intervals: [2000] }).toBe(1);
    await page.reload();
    await expect(page.getByRole('button', { name: '暂停自动清理' })).toHaveCount(0);
    expect(await (await page.request.get(endpoint, { headers })).json()).toMatchObject({ manualOnly: true });
    await page.getByRole('button', { name: '清理记录' }).click();
    await expect(dialog).toContainText('本次拦截已触发自动暂停');
    await expect(dialog).toContainText('实际删除 0 个');
    await expect(dialog).toContainText('超出全仓文件占比上限');
    await dialog.getByRole('button', { name: '查看文件与原因' }).click();
    await expect(dialog).toContainText('ci/old');
    await expect(dialog).toContainText('release/old');
    await page.screenshot({ path: testInfo.outputPath('blocked.png') });
    await page.keyboard.press('Escape');
  } else {
    const paused = responseFor(page, 'PUT', endpoint + '/schedule');
    await page.getByRole('button', { name: '暂停自动清理' }).click();
    expect(await (await paused).json()).toMatchObject({ manualOnly: true });
  }
  await expect(page.getByRole('button', { name: '设置每日清理' })).toBeDisabled();
  expect((await page.request.get('/repository/' + repo.name + '/ci/old', { headers })).status()).toBe(200);
});

test('manual retention requires the reviewed saved plan and invalidates it when the repository changes', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'smoke-cleanup-manual');
  const endpoint = '/api/v1/repositories/' + repo.id + '/retention';
  const files = '/repository/' + repo.name + '/';
  const put = async (path: string) => {
    expect((await page.request.put(files + path, { headers, data: path })).status()).toBe(201);
  };
  await put('ci/log.txt');
  await page.goto('/repositories/' + repo.id + '?tab=retention');
  await page.getByRole('button', { name: /^Clean up old Raw files/ }).click();
  const preview = page.getByRole('button', { name: 'Dry-Run Sweep', exact: true });
  await preview.click();
  const result = page.getByTestId('retention-run-result');
  await expect(result).toContainText('unsaved draft');
  expect((await page.request.get(endpoint, { headers })).status()).toBe(404);
  const config = await page.request.put(endpoint, { headers, data: {
    enabled: false, maxAgeDays: 0, keepLastVersions: 0, pathPrefix: 'ci/', minSizeBytes: 1,
  } });
  expect(config.status()).toBe(200);
  await page.reload();
  await page.getByRole('combobox', { name: 'Execution mode' }).click();
  await page.getByRole('option', { name: 'Manual confirmation' }).click();
  const save = responseFor(page, 'PUT', endpoint);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  expect(await (await save).json()).toMatchObject({ enabled: true, manualOnly: true });
  const execute = page.getByRole('button', { name: 'Execute Cleanup', exact: true });
  await expect(execute).toBeDisabled();
  for (const status of [409, 200]) {
    const forecast = responseFor(page, 'POST', endpoint + '/run');
    await preview.click();
    const plan = await (await forecast).json();
    expect(plan.planId).toBeTruthy();
    await expect(result).toContainText('ci/log.txt');
    await expect(result).toContainText('Valid until');
    if (status === 409) {
      await page.screenshot({ path: testInfo.outputPath('manual-preview.png') });
      await put('other.txt');
    }
    await execute.click();
    const dialog = page.getByRole('dialog');
    await expect(dialog).toContainText(repo.name);
    await dialog.getByRole('switch').click();
    const run = responseFor(page, 'POST', endpoint + '/run');
    await dialog.getByRole('button', { name: 'Execute Cleanup', exact: true }).click();
    const response = await run;
    expect(response.request().postDataJSON()).toEqual({ dryRun: false, planId: plan.planId });
    expect(response.status()).toBe(status);
    await expect(execute).toBeDisabled();
    expect((await page.request.get(files + 'ci/log.txt', { headers })).status()).toBe(status === 409 ? 200 : 404);
    expect((await page.request.get(files + 'other.txt', { headers })).status()).toBe(200);
  }
  await page.getByRole('button', { name: 'Cleanup history' }).click();
  const history = page.getByRole('dialog', { name: 'Cleanup history' });
  await history.getByRole('button', { name: 'Show files and reasons' }).click();
  await expect(history).toContainText('ci/log.txt');
  await expect(history).not.toContainText('other.txt');
  await page.screenshot({ path: testInfo.outputPath('history.png') });
});

test('an authenticated 64 MiB Raw download keeps the bytes and filename', async ({ page }) => {
  test.setTimeout(90_000);
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'smoke-large-download');
  const filename = 'large-fixture.bin';
  const payload = Buffer.alloc(64 * 1024 * 1024, 0x76);
  const res = await page.request.put('/repository/' + repo.name + '/' + filename, {
    headers: { ...headers, 'content-type': 'application/octet-stream' }, data: payload,
  });
  expect(res.status()).toBe(201);
  await page.goto('/repositories/' + repo.id + '?view=list&path=' + filename);
  await downloadAndCheck(page, filename, sha256(payload));
});

test('OCI directory tree sorts versions across pages, not each lexical page in isolation', async ({ page }) => {
  const headers = await signIn(page);
  const name = 'smoke-oci-tree-order';
  const created = await page.request.post('/api/v1/repositories', { headers, data: { name, format: 'oci', type: 'hosted' } });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  const prefix = 'manifests/tags/test/service/';
  for (const tag of ['0.1.0-2', '2.9.0', '0.1.0-10', '0.1.0-100', 'latest', '0.1.0-99', '2.10.0']) {
    const res = await page.request.put('/v2/' + name + '/test/service/manifests/' + tag, {
      headers: { ...headers, 'Content-Type': 'application/vnd.oci.image.manifest.v1+json' },
      data: '{"schemaVersion":2}',
    });
    expect(res.status()).toBe(201);
  }
  // Exercise the real API cursor with a small page rather than hundreds of pushes.
  await page.route('**/assets/tree?**', async (route) => {
    const url = new URL(route.request().url());
    if (url.searchParams.get('prefix') === prefix) {
      url.searchParams.set('limit', '3');
      await route.continue({ url: url.href });
    } else await route.continue();
  });
  await page.goto('/repositories/' + repo.id + '?view=tree&path=' + encodeURIComponent(prefix + '2.10.0'));
  const names = page.locator('button span[title^="' + prefix + '"]').filter({ hasText: /^(latest|\d)/ });
  await expect(names).toHaveText(['latest', '2.10.0', '2.9.0']);
  const more = page.getByRole('button', { name: 'Load more...', exact: true });
  await more.click();
  await expect(names).toHaveText(['latest', '2.10.0', '2.9.0', '0.1.0-100', '0.1.0-99', '0.1.0-10']);
  await more.click();
  await expect(names).toHaveText(['latest', '2.10.0', '2.9.0', '0.1.0-100', '0.1.0-99', '0.1.0-10', '0.1.0-2']);
  await expect(more).toHaveCount(0);
});

test('archiving a failed job removes the dashboard alert without removing its error or history', async ({ page }) => {
  const container = process.env.ARKA_CONSOLE_E2E_FIXTURE_DB_CONTAINER ?? '';
  test.skip(!/^arka-console-e2e\.[a-zA-Z0-9]+$/.test(container), 'requires the browser harness to own the disposable DB');
  const label = execFileSync('docker', ['inspect', '--format', '{{index .Config.Labels "arka.console-e2e"}}', container], { encoding: 'utf8' }).trim();
  expect(label).toBe('true');
  const jobId = 'f0000000-0000-4000-8000-00000000a014';
  execFileSync('docker', ['exec', container, 'psql', '-XAt', '-v', 'ON_ERROR_STOP=1', '-U', 'arka_console_e2e', '-d', 'arka_console_e2e', '-c',
    "INSERT INTO async_jobs (id,kind,status,payload,created_at,completed_at,attempts,last_error) VALUES ('" + jobId +
    "','migration_sync','dead_letter','{}', now()-interval '30 days',now()-interval '29 days',5,'fixture npm reindex failure')"]);
  const headers = await signIn(page);
  await page.goto('/');
  const alert = page.getByRole('link', { name: /failed or dead-letter job/ });
  await expect(alert).toBeVisible();
  await alert.click();
  await expect(page).toHaveURL(/attention=open$/);
  const row = page.getByRole('row').filter({ hasText: 'f0000000' });
  await row.getByRole('button', { name: 'Archive alert' }).click();
  const dialog = page.getByRole('dialog', { name: 'Archive alert' });
  const confirm = dialog.getByRole('button', { name: 'Archive alert', exact: true });
  await expect(confirm).toBeDisabled();
  await dialog.getByRole('textbox', { name: 'Reason for archiving' }).fill('Verified the fixture; record kept.');
  const archived = responseFor(page, 'PUT', '/api/v1/jobs/' + jobId + '/acknowledgement');
  await confirm.click();
  expect((await archived).status()).toBe(200);
  await expect(row).toHaveCount(0);
  await expect(page.getByText('No open failures', { exact: true })).toBeVisible();
  await page.goto('/');
  await expect(alert).toHaveCount(0);
  await page.getByRole('link', { name: 'View 1 archived failures' }).click();
  await expect(row.getByText('Dead-Letter', { exact: true })).toBeVisible();
  await row.click();
  await expect(page.getByText('fixture npm reindex failure', { exact: true })).toBeVisible();
  await expect(page.getByText('Verified the fixture; record kept.', { exact: true })).toBeVisible();
  await row.getByRole('button', { name: 'Reopen alert' }).click();
  const reopened = responseFor(page, 'PUT', '/api/v1/jobs/' + jobId + '/acknowledgement');
  await page.getByRole('dialog', { name: 'Reopen alert' }).getByRole('button', { name: 'Reopen alert' }).click();
  expect((await reopened).status()).toBe(200);
  const summary = await page.request.get('/api/v1/jobs/summary', { headers });
  expect(await summary.json()).toMatchObject({ openFailures: 1, acknowledgedFailures: 0 });
  await page.goto('/');
  await expect(alert).toBeVisible();
});

test('Maven tree descending versions and off-page deep link stay consistent', async ({ page }) => {
  const headers = await signIn(page);
  const name = 'smoke-maven-tree-order';
  const created = await page.request.post('/api/v1/repositories', { headers, data: { name, format: 'maven', type: 'hosted' } });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  const prefix = 'cn/team/api/';
  const versions = ['1.0.0-rc.2', '2.9.0', '1.0.0-rc.10', '2.10.0', '1.0.0-rc.100'];
  for (const version of versions) {
    const path = prefix + version + '/api-' + version + '.pom';
    const res = await page.request.put('/repository/' + name + '/' + path, {
      headers: { ...headers, 'Content-Type': 'application/xml' },
      data: '<project><modelVersion>4.0.0</modelVersion><groupId>cn.team</groupId><artifactId>api</artifactId><version>' + version + '</version></project>',
    });
    expect(res.status()).toBe(201);
  }
  await page.route('**/assets/tree?**', async (route) => {
    const url = new URL(route.request().url());
    if (url.searchParams.get('prefix') === prefix && !url.searchParams.has('focus')) url.searchParams.set('limit', '2');
    await route.continue({ url: url.href });
  });
  const selectedPath = prefix + '1.0.0-rc.2/api-1.0.0-rc.2.pom';
  await page.goto('/repositories/' + repo.id + '?view=tree&path=' + encodeURIComponent(selectedPath));
  await expect(page.getByText('Selected location (outside loaded page)', { exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'api-1.0.0-rc.2.pom', exact: true })).toBeVisible();
  const treeNames = page.locator('button span[title^="' + prefix + '"]').filter({ hasText: /^\d/ });
  await expect(treeNames).toHaveText(['1.0.0-rc.2', '2.10.0', '2.9.0']);
  const more = page.getByRole('button', { name: 'Load more...', exact: true });
  await more.click();
  await expect(treeNames).toHaveText(['1.0.0-rc.2', '2.10.0', '2.9.0', '1.0.0-rc.100', '1.0.0-rc.10']);
  await more.click();
  await expect(page.getByText('Selected location (outside loaded page)', { exact: true })).toHaveCount(0);
  await expect(treeNames).toHaveText(['2.10.0', '2.9.0', '1.0.0-rc.100', '1.0.0-rc.10', '1.0.0-rc.2']);
});

test('Cargo component expansion keeps one current version and distinguishes its parent across themes', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const created = await page.request.post('/api/v1/repositories', {
    headers, data: { name: 'cargo-hosted', type: 'hosted', format: 'cargo' },
  });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  const token = await page.request.post('/api/v1/tokens', { headers, data: { name: 'cargo-browser' } });
  expect(token.status()).toBe(201);
  const { plaintext }: CreateApiTokenResponse = await token.json();
  const current = 'aerok-ci-cargo-v2-pod-reuse';
  const other = 'aerok-ci-cargo-v1-linux-reuse';
  const path = (version: string) => 'crates/' + current + '/' + version + '/' + current + '-' + version + '.crate';
  const frame = (data: string) => {
    const bytes = Buffer.from(data);
    const length = Buffer.alloc(4);
    length.writeUInt32LE(bytes.length);
    return Buffer.concat([length, bytes]);
  };
  for (const name of ['aerok-cargo-ci-validation-v2', 'aerok-ci-cargo-v2-linux-reuse', 'aerok-ci-cargo-v2-windows-reuse',
    other, 'aerok-ci-cargo-v1-windows-reuse', current, 'aerok-ci-cargo-v1-pod-reuse']) {
    for (const vers of name === current ? ['0.1.0', '0.2.0-rc.1', '0.2.0'] : ['0.1.0']) {
      const res = await page.request.put('/repository/' + repo.name + '/api/v1/crates/new', {
        headers: { Authorization: plaintext },
        data: Buffer.concat([frame(JSON.stringify({ name, vers, deps: [] })), frame(name + vers)]),
      });
      expect(res.status()).toBe(200);
    }
  }
  for (const size of browserSizes) {
    const mode = await setBrowserSize(page, size);
    for (const view of ['packages', 'tree', 'list']) {
      await page.goto('/repositories/' + repo.id + '?view=' + view + '&path=' + encodeURIComponent(path('0.1.0')));
      await expect(page.getByRole('heading', { name: current + '-0.1.0.crate' })).toBeVisible();
      const selected = page.locator('.lin-nav-row[aria-current="true"]');
      await expect(selected).toHaveCount(1);
      const parent = page.getByRole('button', { name: current, exact: true });
      if (view === 'packages') {
        await expect(parent).toHaveAttribute('aria-expanded', 'true');
        await expect(selected).toHaveAttribute('title', '0.1.0');
        await page.getByRole('button', { name: other, exact: true }).click();
        await expect(page.locator('button[title="0.1.0"]')).toHaveCount(2);
        // Returning to the current group must expose its version even after the list scrolled.
        await parent.click();
        await expect(selected).toHaveAttribute('aria-expanded', 'false');
        await expect(selected).toContainText('0.1.0');
        await parent.press('Enter');
        await expect(selected).toHaveAttribute('title', '0.1.0');
        await expect(page.locator('button[title="0.2.0"]')).toBeVisible();
        await expect(parent).toBeInViewport({ ratio: 0.99 });
        await parent.evaluate((el) => el.blur());
        expect((await selected.boundingBox())!.x).toBeGreaterThan((await parent.boundingBox())!.x + 30);
      }
      await expect(selected).toBeInViewport({ ratio: 0.99 });
      await expect(page.getByText('请先在 Cargo 中配置名为 arka 的仓库。', { exact: true })).toBeVisible();
      expect(await selected.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
      await page.mouse.move(0, 0);
      await page.screenshot({ path: testInfo.outputPath(mode + '-cargo-' + view + '.png'), animations: 'disabled' });
      if (view === 'packages') {
        await page.locator('button[title="0.2.0"]').click();
        await expect(selected).toHaveAttribute('title', '0.2.0');
        await expect(page).toHaveURL((url) => url.searchParams.get('path') === path('0.2.0'));
        await expect(page.getByRole('heading', { name: current + '-0.2.0.crate' })).toBeVisible();
      }
    }
  }
});

test('npm tarball tree orders stored prerelease coordinates across pages', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const name = 'smoke-npm-tree-order';
  const created = await page.request.post('/api/v1/repositories', { headers, data: { name, format: 'npm', type: 'hosted' } });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  const prefix = '@team/api/-/';
  const versions = ['0.1.0-rc.2.abc','0.1.0-rc.10.abc','2.9.0','0.1.0-rc.100.abc','2.10.0'];
  for(const version of versions) {
    const attachment = 'api-' + version + '.tgz';
    const res = await page.request.put('/repository/' + name + '/@team%2fapi', {
      headers, data: { name:'@team/api', versions:{[version]:{name:'@team/api',version}}, 'dist-tags':{latest:version}, _attachments:{[attachment]:{data:Buffer.from('fixture '+version).toString('base64')}} },
    });
    expect(res.ok()).toBe(true);
  }
  await page.route('**/assets/tree?**', async (route) => {
    const url = new URL(route.request().url());
    if (url.searchParams.get('prefix') === prefix && !url.searchParams.has('focus')) url.searchParams.set('limit','2');
    await route.continue({url:url.href});
  });
  const ordered = ['api-2.10.0.tgz','api-2.9.0.tgz','api-0.1.0-rc.100.abc.tgz','api-0.1.0-rc.10.abc.tgz','api-0.1.0-rc.2.abc.tgz'];
  await page.goto('/repositories/' + repo.id + '?view=tree&path=' + encodeURIComponent(prefix + ordered[0]));
  const filenames = page.locator('button span[title^="' + prefix + '"]').filter({hasText:/^api-.*\.tgz$/});
  await expect(filenames).toHaveText(ordered.slice(0,2));
  const more=page.getByRole('button',{name:'Load more...',exact:true});
  await more.click();
  await expect(filenames).toHaveText(ordered.slice(0,4));
  await more.click();
  await expect(filenames).toHaveText(ordered);
  await filenames.last().click();
  await expect(filenames).toHaveText(ordered);
  await page.goto('/search?q=api&repo=' + name);
  const table = page.getByRole('table');
  await expect(table.getByRole('columnheader', { name: 'Artifact name' })).toBeVisible();
  await expect(table.getByRole('columnheader', { name: 'Asset Path' })).toHaveCount(0);
  const hit = table.getByRole('row').filter({ hasText: '0.1.0-rc.100.abc' }).first();
  await expect(hit.getByRole('cell').nth(0)).toHaveText('@team/api');
  await expect(hit.getByRole('cell').nth(1)).toHaveText('0.1.0-rc.100.abc');
  await expect(table).not.toContainText('/-/');
  await page.screenshot({ path: testInfo.outputPath('artifact-search.png') });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(hit.getByRole('link', { name: 'Download', exact: true })).toBeInViewport();
  await page.screenshot({ path: testInfo.outputPath('artifact-search-mobile.png') });
  await hit.getByRole('link', { name: '@team/api' }).click();
  await expect(page).toHaveURL((url) => url.searchParams.get('path') === prefix + ordered[2]);
});

test('protected Raw cleanup survives GC, rejects a path collision and restores the complete batch', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'smoke-retention-bin');
  const endpoint = '/api/v1/repositories/' + repo.id + '/retention';
  const files = '/repository/' + repo.name + '/ci/';
  const data = 'recovery browser fixture';
  for (const name of ['one.txt', 'two.txt']) {
    expect((await page.request.put(files + name, { headers, data })).status()).toBe(201);
  }
  const saved = await page.request.put(endpoint, { headers, data: {
    enabled: true, manualOnly: true, maxAgeDays: 0, keepLastVersions: 0, pathPrefix: 'ci/', minSizeBytes: 1,
  } });
  expect(saved.ok()).toBe(true);
  await page.goto('/repositories/' + repo.id + '?tab=retention');
  await page.getByRole('button', { name: 'Recovery settings' }).click();
  const dialog = page.getByRole('dialog');
  const protect = dialog.getByRole('switch');
  await expect(protect).not.toBeChecked();
  await protect.click();
  await dialog.getByRole('spinbutton').fill('3');
  const setting = responseFor(page, 'PUT', endpoint + '/recovery');
  await dialog.getByRole('button', { name: 'Save recovery settings' }).click();
  expect(await (await setting).json()).toMatchObject({ recoveryDays: 3 });
  await expect(page.getByText('Protected for 3 days')).toBeVisible();
  await page.getByRole('button', { name: 'Dry-Run Sweep' }).click();
  await page.getByRole('button', { name: 'Execute Cleanup', exact: true }).click();
  await expect(dialog).toContainText('restored from cleanup history for 3 days');
  await dialog.getByRole('switch').click();
  const executed = responseFor(page, 'POST', endpoint + '/run');
  await dialog.getByRole('button', { name: 'Execute Cleanup', exact: true }).click();
  const receipt = await (await executed).json();
  expect(receipt.deletedAssets).toBe(2);
  for (let i = 0; i < 2; i++) {
    const gc = await page.request.post('/api/v1/storage/gc', { headers, data: { dryRun: false } });
    expect(gc.ok()).toBe(true);
  }
  expect((await page.request.get(files + 'one.txt', { headers })).status()).toBe(404);
  await page.goto('/storage-pools');
  await page.getByRole('button', { name: 'Usage Details' }).first().click();
  const holds = dialog.locator('dl > div').filter({ hasText: 'Recovery holds only' });
  await expect(holds).toContainText(Buffer.byteLength(data) + ' B');
  await expect(holds).toContainText('Objects · 1');
  await page.screenshot({ path: testInfo.outputPath('capacity-holds.png') });
  await page.goto('/repositories/' + repo.id + '?tab=retention');
  expect((await page.request.put(files + 'two.txt', { headers, data: 'new' })).status()).toBe(201);
  await page.reload();
  await page.getByRole('button', { name: 'Cleanup history' }).click();
  await dialog.getByRole('button', { name: 'Preview restore' }).click();
  await expect(dialog.getByRole('alert')).toContainText('ci/two.txt');
  await expect(dialog.getByRole('button', { name: 'Confirm restore' })).toHaveCount(0);
  await expect(dialog.getByText('ci/one.txt', { exact: true })).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('restore-conflict.png') });
  await page.keyboard.press('Escape');
  const removed = await page.request.delete('/api/v1/repositories/' + repo.id + '/assets', { headers, params: { path: 'ci/two.txt' } });
  expect(removed.ok()).toBe(true);
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await page.getByRole('button', { name: '清理记录' }).click();
  await dialog.getByRole('button', { name: '预演恢复' }).click();
  const confirm = dialog.getByRole('button', { name: '确认恢复' });
  await expect(confirm).toBeDisabled();
  await expect(dialog).toContainText('恢复 2 个文件');
  await expect(dialog.getByText('ci/two.txt', { exact: true })).toBeVisible();
  await dialog.getByRole('switch').click();
  await expect(confirm).toBeEnabled();
  await page.screenshot({ path: testInfo.outputPath('restore-preview.png'), animations: 'disabled' });
  const restored = responseFor(page, 'POST', endpoint + '/history/' + receipt.planId + '/restore');
  await confirm.click();
  expect((await restored).ok()).toBe(true);
  await expect(dialog).toContainText('已于');
  await page.reload();
  await page.getByRole('button', { name: '清理记录' }).click();
  await expect(dialog).toContainText('已于');
  await expect(dialog.getByRole('button', { name: '预演恢复' })).toHaveCount(0);
  for (const name of ['one.txt', 'two.txt']) {
    const downloaded = await page.request.get(files + name, { headers });
    expect(downloaded.ok()).toBe(true);
    expect(sha256(await downloaded.body())).toBe(sha256(data));
  }
});

test('pool usage shows deduplicated references, repository ranking and daily changes with gaps', async ({ page }, testInfo) => {
  const container = process.env.ARKA_CONSOLE_E2E_FIXTURE_DB_CONTAINER ?? '';
  test.skip(!/^arka-console-e2e\.[a-zA-Z0-9]+$/.test(container), 'requires a disposable DB owned by the harness');
  const label = execFileSync('docker', ['inspect', '--format', '{{index .Config.Labels "arka.console-e2e"}}', container], { encoding: 'utf8' }).trim();
  expect(label).toBe('true');
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'smoke-capacity');
  const bytes = Buffer.alloc(6 * 1024 * 1024, 17);
  for (const path of ['a.bin', 'b.bin']) {
    expect((await page.request.put('/repository/' + repo.name + '/' + path, { headers, data: bytes })).ok()).toBe(true);
  }
  const usage = await page.request.get('/api/v1/storage-pools/' + repo.poolId + '/usage', { headers });
  expect(usage.ok()).toBe(true);
  const inventory = await usage.json();
  expect(inventory.logicalBytes - inventory.activeBytes).toBeGreaterThanOrEqual(bytes.length);
  expect(inventory.physicalBytes).toBe(inventory.activeBytes + inventory.heldBytes + inventory.reclaimableBytes);
  // Only previous days are simulated. Today is always the live catalog.
  execFileSync('docker', ['exec', container, 'psql', '-XAt', '-v', 'ON_ERROR_STOP=1', '-U', 'arka_console_e2e', '-d', 'arka_console_e2e', '-c',
    `INSERT INTO storage_pool_daily(pool_id,day,sampled_at,registered_bytes,logical_bytes,removed_bytes,removed_files,collected_blobs,collected_bytes)
     SELECT id,(now() AT TIME ZONE 'UTC')::date-n,now()-n*interval '1 day',
       (32-n)*2097152,(33-n)*3145728,524288,2,1,262144 FROM storage_pools CROSS JOIN generate_series(1,29) n
     WHERE is_default AND n NOT IN (9,10)`]);
  await page.goto('/storage-pools');
  const dialog = page.getByRole('dialog');
  await page.getByRole('button', { name: 'Usage Details' }).first().click();
  await dialog.getByRole('tab', { name: /^Repositories/ }).click();
  await dialog.getByRole('textbox', { name: 'Filter by repository name' }).fill(repo.name);
  const item = dialog.getByRole('row').filter({ hasText: repo.name });
  await expect(item).toContainText('12 MiB');
  await expect(item.getByRole('link')).toHaveAttribute('href', '/repositories/' + repo.id);
  await dialog.getByRole('tab', { name: 'Trends & cleanup' }).click();
  await expect(dialog.getByRole('table').getByRole('row')).toHaveCount(29);
  await selectOption(page, 'Time range', 'Last 7 days');
  await expect(dialog.getByRole('table').getByRole('row')).toHaveCount(8);
  await page.screenshot({ path: testInfo.outputPath('capacity-week.png') });
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await page.getByRole('button', { name: '用量明细' }).first().click();
  await dialog.getByRole('tab', { name: '趋势与清理' }).click();
  await expect(dialog.getByRole('table').getByRole('row')).toHaveCount(29);
  await page.screenshot({ path: testInfo.outputPath('capacity-month.png') });
});

test('background retention preview survives reload, paginates and exports all rows without authorizing deletion', async ({ page }, testInfo) => {
  const large = process.env.ARKA_CONSOLE_E2E_PREVIEW_SCALE === '1';
  if (large) test.setTimeout(180_000);
  const entries = large ? 100_000 : 525;
  const count = entries - 2;
  const display = count.toLocaleString('en-US');
  const container = process.env.ARKA_CONSOLE_E2E_FIXTURE_DB_CONTAINER ?? '';
  test.skip(!/^arka-console-e2e\.[a-zA-Z0-9]+$/.test(container), 'requires the disposable browser database');
  expect(execFileSync('docker', ['inspect', '--format', '{{index .Config.Labels "arka.console-e2e"}}', container],
    { encoding: 'utf8' }).trim()).toBe('true');
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'smoke-async');
  const path = '/repositories/' + repo.id + '?tab=retention';
  const endpoint = '/api/v1/repositories/' + repo.id + '/retention';
  await page.goto(path);
  const run = page.getByRole('button', { name: 'Run in background', exact: true });
  await expect(run).toBeDisabled();
  const file = '/repository/' + repo.name + '/keep.txt';
  expect((await page.request.put(file, { headers, data: 'seed' })).status()).toBe(201);
  execFileSync('docker', ['exec', container, 'psql', '-XAt', '-v', 'ON_ERROR_STOP=1', '-U', 'arka_console_e2e', '-d', 'arka_console_e2e', '-c',
    `INSERT INTO assets(id,repo_id,blob_id,path,content_type,size_bytes,sha256,sha1,md5,updated_at,created_at)
     SELECT gen_random_uuid(),a.repo_id,a.blob_id,'ci/artifact-'||lpad(n::text,6,'0')||'.log',a.content_type,a.size_bytes,a.sha256,a.sha1,a.md5,now(),now()
     FROM assets a JOIN repositories r ON a.repo_id=r.id CROSS JOIN generate_series(1,${entries}) n
     WHERE r.name='smoke-async' AND a.path='keep.txt'`]);
  const saved = await page.request.put(endpoint, { headers, data: {
    enabled: true, manualOnly: true, keepLastVersions: 2, maxAgeDays: 0, pathPrefix: 'ci/',
  } });
  expect(saved.ok()).toBe(true);
  const policy = await saved.json();
  await page.reload();
  const queued = responseFor(page, 'POST', '/api/v1/jobs');
  await run.click();
  const response = await queued;
  expect(response.status()).toBe(202);
  expect(response.request().postDataJSON()).toMatchObject({ dryRun: true, expectedUpdatedAt: policy.updatedAt, repoId: repo.id });
  const job = await response.json();
  await expect(page).toHaveURL(new RegExp('previewJob=' + job.id));
  await page.reload();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText(`Candidate files (${display})`, { timeout: large ? 90_000 : 10_000 });
  await expect(dialog).toContainText('ci/artifact-000003.log');
  await expect(dialog.getByRole('row')).toHaveCount(21);
  await dialog.getByRole('button', { name: 'Next', exact: true }).click();
  await expect(dialog).toContainText('ci/artifact-000023.log');
  await expect(dialog).not.toContainText('ci/artifact-000003.log');
  await page.screenshot({ path: testInfo.outputPath('async-en.png') });
  const download = page.waitForEvent('download', { timeout: large ? 60_000 : 15_000 });
  await dialog.getByRole('button', { name: 'Export all JSONL' }).click();
  const result = await download;
  expect(result.suggestedFilename()).toBe('retention-' + job.id + '.jsonl');
  const lines = (await readFile((await result.path())!, 'utf8')).trim().split('\n');
  expect(lines).toHaveLength(count);
  expect(JSON.parse(lines[0]!)).toMatchObject({ path: 'ci/artifact-000003.log', sizeBytes: 4, ruleGroups: [1] });
  expect(JSON.parse(lines.at(-1)!)).toMatchObject({ path: `ci/artifact-${String(entries).padStart(6,'0')}.log` });
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'Execute Cleanup', exact: true })).toBeDisabled();
  if (large) {
    const tracked = await (await page.request.get('/api/v1/jobs/' + job.id, { headers })).json();
    expect(tracked.retentionPreview).toMatchObject({ scanned: entries + 1, candidateCount: count, logicalBytes: count * 4 });
    expect(JSON.stringify(tracked.result).length).toBeLessThan(4096);
  }
  const snapshot = await page.request.get('/api/v1/repositories/' + repo.id, { headers });
  expect(await snapshot.json()).toMatchObject({ assetCount: entries + 1 });
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await page.goto('/jobs');
  await page.getByRole('row').filter({ hasText: job.id.slice(0, 8) }).click();
  await page.getByRole('link', { name: '查看后台预演' }).click();
  await expect(dialog).toContainText(`候选明细（${display}）`);
  await expect(dialog).toContainText('ci/artifact-000003.log');
  await page.screenshot({ path: testInfo.outputPath('async-zh.png') });
});

test('standalone HTML index works without JavaScript and static reports keep downloads separate', async ({ page, browser }, testInfo) => {
  const headers = await signIn(page);
  const created = await page.request.post('/api/v1/repositories', {
    headers, data: { name: 'smoke-reports', type: 'hosted', format: 'raw', anonymousRead: true },
  });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  const dir = '构建 #42 + 100%';
  const filename = 'summary & notes.html';
  const raw = '<title>CI</title><h1>Build #42</h1><p>Release verification · linux/arm64</p>' +
    '<table><thead><tr><th>Suite</th><th>Passed</th></tr></thead><tbody><tr><td>Unit</td><td>142</td></tr>' +
    '<tr><td>Browser</td><td>18</td></tr></tbody></table><h2>Artifacts</h2><pre>dist/arka.tar.gz</pre>' +
    '<script>document.title="unexpected"</script><img src="/unused-fixture.png"><form><input></form>';
  const root = '/browse/' + repo.name + '/';
  const folder = root + encodeURIComponent(dir) + '/';
  const file = '/repository/' + repo.name + '/' + encodeURIComponent(dir) + '/' + encodeURIComponent(filename);
  expect((await page.request.put(file, { headers: { ...headers, 'Content-Type': 'text/html' }, data: raw })).status()).toBe(201);
  await page.goto('/repositories/' + repo.id + '?tab=html');
  await page.getByRole('link', { name: dir + '/' }).click();
  await expect(page.getByRole('link', { name: 'Open standalone index' })).toHaveAttribute('href', folder);
  await page.getByRole('button', { name: 'Preview report' }).click();
  const frame = page.frameLocator('iframe');
  await expect(frame.getByRole('heading', { name: 'Build #42' })).toBeVisible();
  await expect(frame.locator('script, img, form, input')).toHaveCount(0);
  await expect(page.locator('iframe')).toHaveAttribute('sandbox', '');
  await page.screenshot({ path: testInfo.outputPath('report-console.png') });
  const guest = await browser.newContext({
    baseURL: process.env.ARKA_CONSOLE_E2E_URL, javaScriptEnabled: false, locale: 'zh-CN',
    colorScheme: 'light', viewport: { width: 1000, height: 620 },
  });
  try {
    const index = await guest.newPage();
    await index.goto(root);
    await index.getByRole('link', { name: dir + '/' }).click();
    const download = index.waitForEvent('download');
    await index.getByRole('link', { name: filename }).click();
    expect(await readFile((await (await download).path())!, 'utf8')).toBe(raw);
    await index.screenshot({ path: testInfo.outputPath('index-light.png') });
    await index.getByRole('link', { name: '预览' }).click();
    await expect(index.locator('article h1')).toHaveText('Build #42');
    await expect(index.locator('article td')).toHaveCount(4);
    await expect(index.locator('script, img, form, input')).toHaveCount(0);
    await index.screenshot({ path: testInfo.outputPath('report-light.png') });
    await index.emulateMedia({ colorScheme: 'dark' });
    await index.setViewportSize({ width: 375, height: 720 });
    await index.reload();
    await expect(index.locator('article h1')).toBeVisible();
    await index.screenshot({ path: testInfo.outputPath('report-mobile.png') });
    await index.getByRole('link', { name: repo.name + '/' }).click();
    await expect(index).toHaveURL(new RegExp(root + '$'));

    // A public listing must not turn a blocked download into readable report content.
    const policy = await page.request.put('/api/v1/repositories/' + repo.id + '/security/license-policy', {
      headers, data: { licensePolicyMode: 'enforce', blockUnknownLicense: true },
    });
    expect(policy.status()).toBe(200);
    const apiReport = '/api/v1/repositories/' + repo.id + '/assets/html-report?path=' + encodeURIComponent(dir + '/' + filename);
    for (const route of [file, folder + '?report=' + encodeURIComponent(filename), apiReport]) {
      const denied = await guest.request.get(route);
      expect(denied.status(), route).toBe(403);
      expect(await denied.text()).not.toContain('Release verification');
    }
  } finally {
    await guest.close();
  }
});

test('HTML View navigates authorized group members in resolution order', async ({ page, browser }, testInfo) => {
  const headers = await signIn(page);
  const create = async (name: string, anonymousRead: boolean, memberIds?: string[]) => {
    const resp = await page.request.post('/api/v1/repositories', {
      headers, data: { name, anonymousRead, format: 'raw', type: memberIds ? 'group' : 'hosted', memberIds },
    });
    expect(resp.status()).toBe(201);
    return await resp.json() as Repository;
  };
  const a = await create('index-first', true);
  const b = await create('index-last', true);
  const hidden = await create('index-hidden', false);
  const group = await create('index-public', true, [b.id, hidden.id, a.id]);
  const file = 'build + 42.txt';
  const uploadFile = async (repo: Repository, path: string, data: string) => {
    const put = await page.request.put('/repository/' + repo.name + '/' + path.split('/').map(encodeURIComponent).join('/'), { headers, data });
    expect(put.status()).toBe(201);
  };
  await uploadFile(a, 'releases/' + file, 'fallback');
  await uploadFile(b, 'releases/' + file, 'priority');
  await uploadFile(a, 'releases/notes.txt', 'notes');
  await uploadFile(b, 'releases/build.zip', 'build');
  await uploadFile(hidden, 'private/hidden.txt', 'sensitive');
  await uploadFile(hidden, 'releases/internal.log', 'internal');
  await uploadFile(a, 'README.md', 'readme');
  const checkFile = async (view: Page, name: string, body: string) => {
    const link = view.getByRole('link', { name, exact: true });
    const path = new URL((await link.getAttribute('href'))!, view.url());
    expect(decodeURIComponent(path.pathname)).toBe('/repository/' + group.name + '/releases/' + name);
    const saved = view.waitForEvent('download');
    await link.click();
    expect(await readFile((await (await saved).path())!, 'utf8')).toBe(body);
  };
  await page.goto('/repositories/' + group.id);
  const links = 'ol a[href*="tab=html"]';
  await expect(page.locator(links)).toHaveText(['1index-last', '2index-hidden', '3index-first']);
  await page.getByRole('link', { name: 'releases/', exact: true }).click();
  await checkFile(page, 'internal.log', 'internal');
  await expect(page.getByRole('link', { name: file, exact: true })).toHaveCount(1);
  await checkFile(page, file, 'priority');
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await expect(page.getByRole('table')).toContainText('另有 1 个同路径来源');
  await page.screenshot({ path: testInfo.outputPath('group-merged.png') });
  const guest = await browser.newPage({ baseURL: process.env.ARKA_CONSOLE_E2E_URL, locale: 'en-US' });
  try {
    await guest.goto('/public/repositories/' + group.id + '?tab=html');
    await expect(guest.locator(links)).toHaveText(['1index-last', '2index-first']);
    await expect(guest.locator('body')).not.toContainText(hidden.name);
    await expect(guest.getByRole('table')).not.toContainText('private/');
    await expect(guest.getByRole('table')).toContainText('Files · 3');
    await guest.screenshot({ path: testInfo.outputPath('group-public.png') });
    await guest.getByRole('link', { name: 'releases/', exact: true }).click();
    await guest.reload();
    await expect(guest.getByRole('table')).not.toContainText('internal.log');
    await checkFile(guest, file, 'priority');
    const standalone = await guest.getByRole('link', { name: 'Open standalone index' }).getAttribute('href');
    await guest.goto(standalone! + '?limit=1');
    await expect(guest.locator('body')).not.toContainText(hidden.name);
    await expect(guest.locator('tbody')).toContainText('index-last');
    await checkFile(guest, file, 'priority');
    await guest.locator('a[rel="next"]').click();
    await expect(guest.getByRole('link', { name: 'build.zip' })).toBeVisible();
    await guest.goto(standalone!);
    await guest.emulateMedia({ colorScheme: 'dark' });
    await guest.setViewportSize({ width: 390, height: 750 });
    await guest.screenshot({ path: testInfo.outputPath('group-index-mobile.png') });
    await guest.goto('/public/repositories/' + group.id + '?tab=html');
    await guest.locator(links).first().click();
    await expect(guest).toHaveURL(new RegExp('/public/repositories/' + b.id + '[?]tab=html'));
    await expect(guest.getByRole('heading', { name: b.name })).toBeVisible();
  } finally {
    await guest.close();
  }
});

test('retention protection explains build outputs, directory locks and overlapping policies', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'smoke-guard');
  const path = '/repositories/' + repo.id + '?tab=retention';
  const endpoint = '/api/v1/repositories/' + repo.id + '/retention';
  for (const file of ['ci/app.zip', 'ci/old.log', 'ci/new.log', 'release/v1.zip', 'current']) {
    const res = await page.request.put('/repository/' + repo.name + '/' + file, { headers, data: file });
    expect(res.status()).toBe(201);
  }
  const build = await page.request.post('/api/v1/builds', { headers, data: {
    name: 'release-candidate', number: '42', status: 'success',
    artifacts: [{ repositoryId: repo.id, path: 'ci/app.zip', sha256: sha256('ci/app.zip') }],
  } });
  expect(build.status()).toBe(201);
  for (const data of [
    { name: 'Latest release', allPaths: true, keepLatest: 1 },
    { name: 'Latest CI', pathPrefix: 'ci/', keepLatest: 1 },
  ]) {
    const published = await page.request.post('/api/v1/retention-policies', { headers, data });
    expect(published.status()).toBe(201);
    const { id } = await published.json();
    const binding = await page.request.post('/api/v1/retention-policies/' + id + '/bindings', {
      headers, data: { repoIds: [repo.id], action: 'attach' },
    });
    expect(binding.status()).toBe(204);
  }
  await page.goto(path);
  const sweep = page.getByRole('button', { name: 'Dry-Run Sweep', exact: true });
  const result = page.getByTestId('retention-run-result');
  await sweep.click();
  await expect(result).toContainText('ci/app.zip');
  await page.getByRole('button', { name: 'Protection settings', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await selectOption(page, 'Build outputs', 'Protect all build outputs and promoted copies');
  await dialog.getByLabel('Protected directory').fill('../');
  const save = dialog.getByRole('button', { name: 'Save', exact: true });
  await expect(save).toBeDisabled();
  await dialog.getByLabel('Protected directory').fill('release/');
  await page.screenshot({ path: testInfo.outputPath('guard-settings.png') });
  const change = responseFor(page, 'PUT', endpoint + '/protection');
  await save.click();
  expect(await (await change).json()).toMatchObject({ buildProtection: 'all', protectedPrefix: 'release/' });
  await expect(result).toBeHidden();
  await expect(page.getByRole('button', { name: 'Execute Cleanup', exact: true })).toBeDisabled();
  await sweep.click();
  await expect(result).toContainText('kept 2 additional files');
  await expect(result).toContainText('ci/old.log');
  await expect(result).not.toContainText('ci/app.zip');
  await expect(result).not.toContainText('release/v1.zip');
  await page.reload();
  await page.getByRole('button', { name: 'Explain a file' }).click();
  const check = async (file: string) => {
    await dialog.getByLabel('Exact file path').fill(file);
    await dialog.getByRole('button', { name: 'Check file' }).click();
  };
  await check('ci/new.log');
  await expect(dialog).toContainText('Keep latest');
  await expect(dialog).toContainText('Latest CI · v1');
  await expect(dialog).toContainText('Latest release · v1');
  await page.screenshot({ path: testInfo.outputPath('guard-overlap.png') });
  await check('ci/old.log');
  await expect(dialog).toContainText('Cleanup candidate');
  await check('release/v1.zip');
  await expect(dialog).toContainText('in the protected directory');
  await check('missing.txt');
  await expect(dialog).toContainText('File not found');
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await page.getByRole('button', { name: '查询文件去留' }).click();
  await dialog.getByLabel('仓库内的完整文件路径').fill('ci/app.zip');
  await dialog.getByRole('button', { name: '查询', exact: true }).click();
  await expect(dialog).toContainText('文件路径和内容与构建记录一致');
  await page.screenshot({ path: testInfo.outputPath('guard-build.png') });
});

test('binding impact compares two repositories and the asset inspector explains a protected snapshot', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const create = async (name: string, format: string) => {
    const response = await page.request.post('/api/v1/repositories', { headers, data: { name, format, type: 'hosted' } });
    expect(response.status()).toBe(201);
    return await response.json() as Repository;
  };
  const raw = await create('impact-ci', 'raw');
  const java = await create('impact-java', 'maven');
  const put = async (repo: Repository, path: string) => {
    const file = await page.request.put('/repository/' + repo.name + '/' + path, { headers, data: path });
    expect(file.status()).toBe(201);
  };
  for (const file of ['old.log', 'test.log', 'new.log']) await put(raw, 'ci/' + file);
  const dir = 'org/example/app/1-SNAPSHOT/';
  const stem = (i: number) => dir + 'app-1-20261222.0' + i + '0000-' + i;
  for (const i of [1, 2, 3]) {
    await put(java, stem(i) + '.jar');
    await put(java, stem(i) + '-sources.jar');
  }
  const anchor = stem(1) + '.jar';
  const sibling = stem(1) + '-sources.jar';
  const build = await page.request.post('/api/v1/builds', { headers, data: {
    name: 'impact-snapshot', number: '1', status: 'success', artifacts: [{ repositoryId: java.id, path: anchor }],
  } });
  expect(build.status()).toBe(201);
  const published = await page.request.post('/api/v1/retention-policies', { headers, data: {
    name: 'Keep most recent', allPaths: true, keepLatest: 1,
  } });
  expect(published.status()).toBe(201);
  await page.goto('/retention');
  const section = page.locator('section').filter({ has: page.getByRole('heading', { name: 'Keep most recent' }) });
  await section.getByRole('button', { name: 'Bind repositories' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('switch', { name: /impact-ci/ }).click();
  await dialog.getByRole('switch', { name: /impact-java/ }).click();
  const analyze = dialog.getByRole('button', { name: 'Analyze impact' });
  await analyze.click();
  await expect(dialog).toContainText('Analyzed 2/2 repositories');
  await expect(dialog).toContainText('6 added');
  await expect(dialog).toContainText('ci/old.log');
  await expect(dialog).toContainText('Candidates 0 → 4');
  const policy = '/api/v1/repositories/' + java.id + '/retention';
  expect((await page.request.get(policy, { headers })).status()).toBe(404);
  await page.screenshot({ path: testInfo.outputPath('impact.png') });
  await dialog.getByRole('switch', { name: /impact-ci/ }).click();
  await expect(dialog).not.toContainText('Analyzed 2/2 repositories');
  await dialog.getByRole('button', { name: 'Bind repositories (1)' }).click();
  await expect(section.getByRole('link', { name: java.name })).toBeVisible();
  const saved = await (await page.request.get(policy, { headers })).json();
  const protection = await page.request.put(policy + '/protection', { headers, data: {
    buildProtection: 'all', protectedPrefix: '', expectedUpdatedAt: saved.updatedAt,
  } });
  expect(protection.status()).toBe(200);
  const inspect = async (repo: Repository, path: string) => {
    await page.goto('/repositories/' + repo.id + '?' + new URLSearchParams({ view: 'tree', path }));
    await page.getByRole('button', { name: 'Explain a file', exact: true }).click();
  };
  await inspect(raw, 'ci/old.log');
  await expect(dialog).toContainText('No retention policy');
  await page.keyboard.press('Escape');
  await inspect(java, sibling);
  await expect(dialog).toContainText('A protected file retains');
  await expect(dialog).toContainText(anchor);
  await dialog.getByRole('link', { name: 'Open repository retention' }).click();
  await expect(page).toHaveURL(new RegExp('tab=retention'));
  await page.goto('/repositories/' + java.id + '?' + new URLSearchParams({ view: 'tree', path: sibling }));
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await page.getByRole('button', { name: '查询文件去留' }).click();
  await expect(dialog).toContainText('受保护的关联文件');
  await expect(dialog).toContainText(anchor);
  await page.screenshot({ path: testInfo.outputPath('snapshot-guard.png') });
});

test('background impact survives navigation, rolls back selected bindings and links cleanup receipts', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const library = '/api/v1/retention-policies';
  const name = 'Build log rotation';
  const ids: string[] = [];
  for (const repo of ['nightly-log', 'release-log']) {
    const response = await page.request.post('/api/v1/repositories', { headers, data: { name: repo, format: 'raw', type: 'hosted' } });
    expect(response.status()).toBe(201);
    ids.push((await response.json()).id);
    for (const path of ['old.log', 'test.log', 'new.log']) {
      expect((await page.request.put('/repository/' + repo + '/ci/' + path, { headers, data: path })).status()).toBe(201);
    }
  }
  const versions: string[] = [];
  for (const keepLatest of [1, 2, 3]) {
    const response = await page.request.post(library, { headers, data: { name, keepLatest, pathPrefix: 'ci/', previousVersion: versions.length } });
    expect(response.status()).toBe(201);
    versions.push((await response.json()).id);
  }
  const attach = await page.request.post(library + '/' + versions[2] + '/bindings', { headers, data: { action: 'attach', repoIds: ids } });
  expect(attach.status()).toBe(204);
  await page.goto('/retention');
  const source = page.locator('section').filter({ hasText: name }).filter({ hasText: 'v3' });
  await source.getByRole('button', { name: 'Roll back', exact: true }).click();
  const dialog = page.getByRole('dialog');
  const filter = dialog.getByRole('textbox', { name: 'Find a repository' });
  await filter.fill('nightly');
  await dialog.getByRole('button', { name: 'Select all matches' }).click();
  await expect(dialog.getByRole('button', { name: 'Roll back to v2 (1)' })).toBeDisabled();
  await filter.fill('');
  await dialog.getByRole('button', { name: 'Select all matches' }).click();
  await dialog.getByRole('button', { name: 'Analyze impact' }).click();
  await expect(dialog).toContainText('2 added');
  await selectOption(page, 'Target version', 'v1 · ci/');
  await expect(dialog.getByRole('button', { name: 'Roll back to v1 (2)' })).toBeDisabled();
  const queued = responseFor(page, 'POST', library + '/' + versions[0] + '/impact-jobs');
  await dialog.getByRole('button', { name: 'Analyze in background' }).click();
  const job = await (await queued).json();
  await expect(page).toHaveURL(/impactJob=/);
  await page.goto('/jobs');
  await page.getByRole('row').filter({ hasText: job.id.slice(0, 8) }).getByRole('link', { name: /View analysis/ }).click();
  await expect(dialog).toContainText('4 added');
  await expect(dialog).toContainText('v3 → v1');
  await page.screenshot({ path: testInfo.outputPath('analysis.png') });
  await dialog.getByRole('button', { name: 'Review binding changes' }).click();
  await expect(dialog).toContainText('Analysis completed');
  await expect(dialog.getByRole('button', { name: 'Roll back to v1 (2)' })).toBeEnabled();
  await dialog.getByRole('switch', { name: 'release-log' }).click();
  const confirm = dialog.getByRole('button', { name: 'Roll back to v1 (1)' });
  await expect(confirm).toBeDisabled();
  await dialog.getByRole('button', { name: 'Analyze impact' }).click();
  await expect(confirm).toBeEnabled();
  await page.screenshot({ path: testInfo.outputPath('rollback.png') });
  await confirm.click();
  await expect(dialog).not.toBeVisible();
  const policy = (i: number) => '/api/v1/repositories/' + ids[i] + '/retention';
  for (const i of [0, 1]) {
    const result = await page.request.get(policy(i), { headers });
    expect((await result.json()).bindings[0].id).toBe(versions[i === 0 ? 0 : 2]);
  }
  const run = policy(0) + '/run';
  const preview = await page.request.post(run, { headers, data: { dryRun: true } });
  expect(preview.status()).toBe(200);
  const plan = await preview.json();
  expect(plan.deletedAssets).toBe(2);
  const live = await page.request.post(run, { headers, data: { dryRun: false, planId: plan.planId } });
  expect(live.status()).toBe(200);
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await page.getByRole('button', { name: '清理总览' }).click();
  await selectOption(page, '统计周期', '最近 30 天');
  await expect(dialog).toContainText('清理 2 个文件');
  await expect(dialog.getByRole('link', { name: 'release-log' })).toHaveCount(0);
  await page.screenshot({ path: testInfo.outputPath('overview.png') });
  await dialog.getByRole('link', { name: 'nightly-log' }).click();
  await expect(dialog).toContainText('清理前后全仓文件数 3 → 1');
  await page.screenshot({ path: testInfo.outputPath('inventory.png') });
  await page.keyboard.press('Escape');
  await expect(page).toHaveURL('/repositories/' + ids[0] + '?tab=retention');
  await expect(dialog).not.toBeVisible();
});

test('retention version history compares rules, archives and restores without rebinding', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const name = 'Release snapshots';
  const repo = await createRawRepository(page, 'version-audit');
  const path = '/api/v1/retention-policies';
  const versions: string[] = [];
  for (const keepLatest of [3, 7, 10]) {
    const response = await page.request.post(path, { headers, data: {
      name, pathPrefix: keepLatest === 3 ? 'ci/' : 'release/', keepLatest, previousVersion: versions.length,
    } });
    expect(response.status()).toBe(201);
    versions.push((await response.json()).id);
  }
  const assigned = await page.request.post(path + '/' + versions[0] + '/bindings', { headers, data: { action: 'attach', repoIds: [repo.id] } });
  expect(assigned.status()).toBe(204);
  await page.goto('/retention');
  const row = (n: number) => page.locator('section').filter({ hasText: name }).filter({ has: page.getByText('v' + n, { exact: true }) });
  const dialog = page.getByRole('dialog');
  await row(1).getByRole('button', { name: 'Version details' }).click();
  await expect(dialog).toContainText('Repositories bound · 1');
  await expect(dialog.getByRole('button', { name: 'Archive version' })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await row(3).getByRole('button', { name: 'Version details' }).click();
  await selectOption(page, 'Compare against', 'v1 · ci/');
  await expect(dialog).toContainText('→ release/');
  await expect(dialog).toContainText('→ 10');
  await expect(dialog).toContainText('Published version');
  await page.screenshot({ path: testInfo.outputPath('compare.png') });
  await dialog.getByRole('button', { name: 'Archive version' }).click();
  await dialog.getByRole('button', { name: 'Confirm archive' }).click();
  await expect(row(3)).toHaveCount(0);
  await expect(row(1).getByRole('button', { name: 'Upgrade to v2' })).toBeVisible();
  await row(2).getByRole('button', { name: 'New version' }).click();
  await expect(dialog.getByRole('button', { name: 'Publish v4' })).toBeVisible();
  await page.keyboard.press('Escape');
  await page.getByRole('switch', { name: 'Show archived (1)' }).click();
  await expect(row(3).getByRole('button', { name: 'Bind repositories' })).toHaveCount(0);
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await row(3).getByRole('button', { name: '版本详情' }).click();
  await expect(dialog).toContainText('归档策略版本');
  await page.screenshot({ path: testInfo.outputPath('archive.png') });
  await dialog.getByRole('button', { name: '恢复版本' }).click();
  await expect(row(3).getByRole('button', { name: '绑定仓库' })).toBeVisible();
  await expect(row(1).getByRole('link', { name: repo.name })).toBeVisible();
  await row(3).getByRole('button', { name: '版本详情' }).click();
  await expect(dialog).toContainText('恢复策略版本');
});

test('repository batches apply quotas and require impact review for retention', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const repos: Repository[] = [];
  for (const name of ['aa-batch-ci', 'aa-batch-docs']) {
    const response = await page.request.post('/api/v1/repositories', { headers, data: { name, type: 'hosted', format: 'raw' } });
    expect(response.status()).toBe(201);
    repos.push(await response.json());
  }
  const version = await page.request.post('/api/v1/retention-policies', { headers, data: {
    name: 'Keep release packages', pathPrefix: 'release/', protectOnly: true,
  } });
  expect(version.status()).toBe(201);
  const id = (await version.json()).id;
  await page.goto('/repositories');
  for (const r of repos) await page.getByRole('checkbox', { name: 'Select repository ' + r.name }).click();
  await page.getByRole('button', { name: 'Set quotas', exact: true }).click();
  const dialog = page.getByRole('dialog');
  const save = dialog.getByRole('button', { name: 'Update quotas (2)' });
  await expect(save).toBeDisabled();
  await dialog.getByRole('switch').click();
  await dialog.getByRole('spinbutton').first().fill('2048');
  await expect(save).toBeDisabled();
  await dialog.getByRole('switch').click();
  await page.screenshot({ path: testInfo.outputPath('quotas.png') });
  const changed = responseFor(page, 'PUT', '/api/v1/repository-quotas');
  await save.click();
  expect((await changed).status()).toBe(204);
  for (const r of repos) {
    expect(await (await page.request.get('/api/v1/repositories/' + r.id, { headers })).json()).toMatchObject({
      quotaBytes: 2147483648, quotaWarnPercent: 80, anonymousRead: false,
    });
  }
  await page.getByRole('button', { name: 'Bind retention policy' }).click();
  await dialog.getByRole('combobox').click();
  await page.getByRole('option', { name: /Keep release packages/ }).click();
  await dialog.getByRole('button', { name: 'Review repositories' }).click();
  const bind = dialog.getByRole('button', { name: 'Bind repositories (2)' });
  await expect(bind).toBeDisabled();
  await dialog.getByRole('button', { name: 'Analyze impact' }).click();
  await expect(bind).toBeEnabled();
  await page.screenshot({ path: testInfo.outputPath('batch-policy.png') });
  await bind.click();
  await expect(dialog).not.toBeVisible();
  for (const r of repos) {
    const policy = await page.request.get('/api/v1/repositories/' + r.id + '/retention', { headers });
    expect((await policy.json()).bindings[0]).toMatchObject({ id, protectOnly: true });
  }
});

test('HTML report links survive reload and reviewed files support expiring and indefinite holds', async ({ page, browser }, testInfo) => {
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'report-holds');
  const root = '/repositories/' + repo.id;
  const api = '/api/v1' + root + '/retention';
  const paths = ['reports/a + 1.html', 'reports/b.html', 'reports/c.log'];
  for (const path of paths) {
    const uploaded = await page.request.put('/repository/' + repo.name + '/' + path.split('/').map(encodeURIComponent).join('/'), {
      headers, data: '<h1>' + path + '</h1><script>window.close()</script>',
    });
    expect(uploaded.status()).toBe(201);
  }
  const saved = await page.request.put(api, { headers, data: { enabled: true, manualOnly: true, maxAgeDays: 0, keepLastVersions: 0, minSizeBytes: 1 } });
  expect(saved.ok()).toBe(true);
  await page.goto(root + '?tab=html&dir=reports%2F');
  const target = await page.getByRole('link', { name: 'Open standalone index' }).getAttribute('href');
  expect(target).toBe('/directory/' + repo.id + '?tab=html&dir=reports%2F');
  const guest = await browser.newPage({ baseURL: process.env.ARKA_CONSOLE_E2E_URL, locale: 'en-US' });
  try {
    await guest.goto(target + '&report=a+%2B+1.html');
    await expect(guest.getByRole('button', { name: 'Sign In' })).toBeVisible();
    await guest.getByLabel(/^Username\*?$/).fill('admin');
    await guest.getByLabel(/^Password\*?$/).fill(adminPassword);
    await guest.getByRole('button', { name: 'Sign In' }).click();
    await expect(guest.frameLocator('iframe').getByRole('heading')).toHaveText(paths[0]!);
    await expect(guest.locator('iframe')).toHaveAttribute('sandbox', '');
  } finally { await guest.close(); }
  const dialog = page.getByRole('dialog');
  const heading = page.frameLocator('iframe').getByRole('heading');
  await page.getByRole('button', { name: 'Preview report' }).first().click();
  await expect(heading).toHaveText(paths[0]!);
  await page.reload();
  await expect(heading).toHaveText(paths[0]!);
  await dialog.getByRole('button', { name: 'Next report' }).click();
  await expect(heading).toHaveText(paths[1]!);
  await expect(page.locator('iframe')).toHaveAttribute('sandbox', '');
  await page.screenshot({ path: testInfo.outputPath('reports.png') });
  await page.keyboard.press('Escape');
  await expect(page).not.toHaveURL(/report=/);
  await page.getByRole('button', { name: 'Protect files' }).click();
  for (const path of paths.slice(0, 2)) await page.getByRole('switch', { name: 'Select file ' + path }).click();
  await selectOption(page, 'Hold duration', '7 days');
  await page.getByRole('button', { name: 'Set file hold' }).click();
  await page.screenshot({ path: testInfo.outputPath('batch-holds.png') });
  const protect = responseFor(page, 'PUT', api + '/holds');
  await page.getByRole('button', { name: 'Confirm hold' }).click();
  expect((await protect).status()).toBe(204);
  const preview = async () => (await page.request.post(api + '/run', { headers, data: { dryRun: true } })).json();
  expect(await preview()).toMatchObject({ deletedAssets: 1, guardedFiles: 2, deletedPaths: ['reports/c.log'] });
  await page.goto(root + '?' + new URLSearchParams({ view: 'tree', path: paths[0]! }));
  await page.getByRole('button', { name: 'Explain a file', exact: true }).click();
  await expect(dialog).toContainText('The path and digest match a retention hold.');
  await selectOption(page, 'Hold duration', 'Indefinite');
  await dialog.getByRole('button', { name: 'Change duration' }).click();
  await dialog.getByRole('button', { name: 'Confirm hold' }).click();
  await expect(dialog).toContainText('Protected · Indefinite');
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await page.goto(root + '?tab=retention');
  await page.getByRole('button', { name: /7 天内到期 1 个/ }).click();
  for (const path of paths.slice(0, 2)) await dialog.getByRole('switch', { name: path }).click();
  await dialog.getByRole('button', { name: '解除保护' }).click();
  await page.screenshot({ path: testInfo.outputPath('holds.png') });
  await dialog.getByRole('button', { name: '确认解除' }).click();
  await expect(dialog).toContainText('暂无文件保护记录');
  expect(await preview()).toMatchObject({ deletedAssets: 3 });
});

test('bulk grant review limits report history to visible paths and preserves independent grants', async ({ page, browser }, testInfo) => {
  const headers = await signIn(page);
  const username = 'batch-report-reader';
  const password = 'batch-report-reader-password';
  const created = await page.request.post('/api/v1/users', { headers, data: { username, role: 'member', password } });
  expect(created.status()).toBe(201);
  const user: User = await created.json();
  const repos: Repository[] = [];
  for (const name of ['aa-perms-one', 'aa-perms-two']) {
    const response = await page.request.post('/api/v1/repositories', { headers, data: { name, type: 'hosted', format: 'raw' } });
    expect(response.status()).toBe(201);
    repos.push(await response.json());
  }
  const repo = repos[0]!;
  for (const path of ['builds/100/index.html', 'builds/101/index.html', 'builds/101/coverage.htm', 'private/index.html', 'builds/101/output.txt']) {
    const put = await page.request.put('/repository/' + repo.name + '/' + path, {
      headers, data: '<h1>' + path + '</h1><script>window.close()</script>',
    });
    expect(put.status()).toBe(201);
  }
  const grants = '/api/v1/repositories/' + repo.id + '/grants';
  const independent = await page.request.put(grants, { headers, data: { userId: user.id, permission: 'read', pathPrefix: 'other/' } });
  expect(independent.ok()).toBe(true);
  await page.goto('/repositories');
  for (const item of repos) await page.getByRole('checkbox', { name: 'Select repository ' + item.name }).click();
  await page.getByRole('button', { name: 'Bulk permissions' }).click();
  const dialog = page.getByRole('dialog');
  await selectOption(page, 'User', username);
  await dialog.getByLabel('Path or coordinate prefix').fill('builds/');
  await selectOption(page, 'Target permission', 'Repository admin');
  const review = dialog.getByRole('button', { name: 'Preview permissions' });
  await expect(review).toBeDisabled();
  await selectOption(page, 'Target permission', 'Read');
  await review.click();
  await expect(dialog.getByText('No direct grant', { exact: false })).toHaveCount(2);
  await expect(dialog.getByText(/Active accounts · 1 .*Estimated changes · 1/)).toHaveCount(2);
  const apply = dialog.getByRole('button', { name: 'Apply permissions' });
  await expect(apply).toBeDisabled();
  expect((await (await page.request.get(grants, { headers })).json()).total).toBe(1);
  await dialog.getByRole('switch').click();
  await expect(apply).toBeEnabled();
  await page.screenshot({ path: testInfo.outputPath('grant-diff.png'), animations: 'disabled' });
  await apply.click();
  await expect(dialog).toBeHidden();
  expect((await (await page.request.get(grants, { headers })).json()).total).toBe(2);
  const team = await page.request.post('/api/v1/teams', { headers, data: { name: 'batch-report-team', role: 'member' } });
  expect(team.ok()).toBe(true);
  for (const target of ['Write', 'Revoke direct grant']) {
    await page.getByRole('button', { name: 'Bulk permissions' }).click();
    await selectOption(page, 'Subject type', 'Team');
    await selectOption(page, 'Team', 'batch-report-team');
    await dialog.getByLabel('Path or coordinate prefix').fill('qa/');
    await selectOption(page, 'Target permission', target);
    await review.click();
    await dialog.getByRole('switch').click();
    await apply.click();
    await expect(dialog).toBeHidden();
    expect((await (await page.request.get(grants, { headers })).json()).total).toBe(target === 'Write' ? 3 : 2);
  }
  await page.goto('/access?tab=users');
  await page.getByRole('row').filter({ hasText: username }).getByRole('button', { name: 'Repository access' }).click();
  await dialog.getByRole('textbox', { name: 'Search repositories' }).fill('aa-perms-');
  const pathCheck = dialog.getByRole('textbox', { name: 'Repository path (optional)' });
  await pathCheck.fill('private/index.html');
  await expect(dialog.getByText('Path matches · 0 repositories')).toBeVisible();
  await pathCheck.fill('builds/101/index.html');
  await expect(dialog.getByText('Path matches · 2 repositories')).toBeVisible();
  await expect(dialog.getByText('Direct grant', { exact: true })).toHaveCount(2);
  await expect(dialog.getByText('other/', { exact: true })).toHaveCount(0);
  await page.screenshot({ path: testInfo.outputPath('account-access.png') });
  await dialog.getByRole('button', { name: 'Add access' }).click();
  await dialog.getByRole('checkbox', { name: repo.name, exact: true }).click();
  await dialog.getByRole('button', { name: 'Configure access' }).click();
  await page.getByLabel('Path or coordinate prefix').fill('new-scope/');
  await review.click();
  await page.getByRole('switch').click();
  await apply.click();
  const added = page.getByRole('row').filter({ hasText: 'new-scope/' });
  await expect(added).toBeVisible();
  await added.getByRole('button', { name: 'Edit', exact: true }).click();
  await selectOption(page, 'Target permission', 'Write');
  await review.click();
  await page.getByRole('switch').click();
  await apply.click();
  await expect(added.getByText('Write', { exact: true })).toBeVisible();
  await added.getByRole('button', { name: 'Revoke', exact: true }).click();
  await page.getByRole('switch').click();
  await page.getByRole('button', { name: 'Confirm revocation' }).click();
  await expect(page.getByText('Revoked one grant for ' + username + ' on ' + repo.name + '.')).toBeVisible();
  await expect(added).toHaveCount(0);
  expect((await (await page.request.get(grants, { headers })).json()).total).toBe(2);
  const teamId = (await team.json()).id as string;
  expect((await page.request.put('/api/v1/teams/' + teamId + '/members/' + user.id, { headers })).ok()).toBe(true);
  const wide = await page.request.put(grants, { headers, data: { teamId, permission: 'write' } });
  expect(wide.ok()).toBe(true);
  const wideId = (await wide.json()).id as string;
  await page.goto('/access?tab=review');
  await expect(page.getByText('Covered by a team grant').first()).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('access-review.png'), animations: 'disabled' });
  await page.getByRole('button', { name: 'Broad permissions', exact: true }).click();
  await expect(page.getByText('batch-report-team', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Inactive accounts', exact: true }).click();
  await expect(page.getByText(username, { exact: true })).toHaveCount(0);
  await page.getByRole('button', { name: 'Broad permissions', exact: true }).click();
  const finding = page.getByText('batch-report-team', { exact: true }).locator('../..');
  await finding.getByRole('button', { name: 'Preview revocation' }).click();
  await expect(dialog.getByText(/Active accounts · 1 .*Estimated changes · 1/)).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Confirm revocation' })).toBeDisabled();
  expect((await (await page.request.get(grants, { headers })).json()).total).toBe(3);
  await dialog.getByRole('switch').click();
  await page.screenshot({ path: testInfo.outputPath('review-revoke.png'), animations: 'disabled' });
  await dialog.getByRole('button', { name: 'Confirm revocation' }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText(/Revoked one grant for batch-report-team/)).toBeVisible();
  await page.getByRole('status').getByRole('link', { name: 'Grant history' }).click();
  await expect(page.getByPlaceholder('Filter by actor, action, or resource...')).toHaveValue(wideId);
  await expect(page.getByText('Removed repo grant').first()).toBeVisible();
  expect((await (await page.request.get(grants, { headers })).json()).total).toBe(2);
  const catalogUrl = '/repositories/' + repo.id + '?tab=html&catalog=1';
  await page.goto(catalogUrl);
  await page.getByRole('button', { name: 'Set team home · builds/101/index.html' }).click();
  await selectOption(page, 'Team', 'batch-report-team');
  await dialog.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('button', { name: 'batch-report-team · Team home' })).toBeVisible();
  const context = await browser.newContext({ baseURL: process.env.ARKA_CONSOLE_E2E_URL, locale: 'en-US' });
  try {
    const reader = await context.newPage();
    const member = await signIn(reader, username, password);
    await expect(reader.getByRole('link', { name: 'Asset review' })).toHaveCount(0);
    expect((await reader.request.get('/api/v1/asset-review?view=large', { headers: member })).status()).toBe(403);
    await reader.goto('/repositories/' + repo.id + '?tab=html');
    await reader.getByRole('link', { name: 'Report catalog' }).click();
    await expect(reader.getByText('Reports · 3')).toBeVisible();
    await expect(reader.getByText('private/')).toHaveCount(0);
    const legacyKey = 'arka.reports.' + user.id + '.' + repo.id;
    await reader.evaluate((key) => localStorage.setItem(key, JSON.stringify({
      home: '', favorites: ['builds/101/coverage.htm', 'private/index.html'],
    })), legacyKey);
    await reader.reload();
    await reader.getByRole('button', { name: 'Import accessible browser bookmarks' }).click();
    const migrated = reader.getByRole('button', { name: 'Remove favorite · builds/101/coverage.htm' });
    await expect(migrated).toBeVisible();
    expect(await reader.evaluate((key) => JSON.parse(localStorage.getItem(key) ?? '{}'), legacyKey))
      .toEqual({ home: '', favorites: ['private/index.html'] });
    await migrated.click();
    await expect(reader.getByRole('button', { name: 'Add favorite · builds/101/coverage.htm' })).toBeVisible();
    const input = reader.getByRole('textbox', { name: 'Search report paths' });
    await input.fill('100/');
    await expect(reader.getByText('Reports · 1')).toBeVisible();
    await reader.getByRole('button', { name: 'Same filename' }).click();
    await expect(reader.getByText('Reports · 2', { exact: true })).toBeVisible();
    await reader.reload();
    await expect(reader.getByRole('heading', { name: 'Report history · index.html' })).toBeVisible();
    await reader.getByRole('button', { name: 'Preview report' }).first().click();
    const frame = reader.frameLocator('iframe');
    await expect(frame.getByRole('heading')).toHaveText('builds/101/index.html');
    await expect(frame.locator('script')).toHaveCount(0);
    await reader.getByRole('button', { name: 'Next report' }).click();
    await expect(frame.getByRole('heading')).toHaveText('builds/100/index.html');
    await reader.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).click();
    await expect(reader.getByRole('dialog')).toBeHidden();
    await expect(reader.getByText('Reports · 2', { exact: true })).toBeVisible();
    await reader.getByRole('button', { name: 'Add favorite · builds/101/index.html' }).click();
    await reader.getByRole('button', { name: 'Set as report home · builds/100/index.html' }).click();
    await expect(reader.getByRole('button', { name: 'Open report home' })).toBeVisible();
    const device = await browser.newContext({ baseURL: process.env.ARKA_CONSOLE_E2E_URL, locale: 'en-US' });
    try {
      const other = await device.newPage();
      await signIn(other, username, password);
      await other.goto(catalogUrl);
      await expect(other.getByRole('button', { name: 'Open report home' })).toBeVisible();
      await expect(other.getByRole('button', { name: 'Remove favorite · builds/101/index.html' })).toBeVisible();
      await other.getByRole('button', { name: 'batch-report-team · Team home' }).click();
      await expect(other.frameLocator('iframe').getByRole('heading')).toHaveText('builds/101/index.html');
    } finally {
      await device.close();
    }
    await reader.reload();
    await reader.getByRole('button', { name: 'Favorites', exact: true }).click();
    await expect(reader.getByText('Reports · 1', { exact: true })).toBeVisible();
    await expect(reader.getByRole('link', { name: 'builds/100/' })).toHaveCount(0);
    await reader.screenshot({ path: testInfo.outputPath('report-history.png') });
    await reader.getByRole('button', { name: 'Open report home' }).click();
    await expect(frame.getByRole('heading')).toHaveText('builds/100/index.html');
    const number = reader.getByRole('textbox', { name: 'Build number' });
    await number.fill('999');
    await reader.getByRole('button', { name: 'Go to build' }).click();
    await expect(reader.getByText('Report unavailable or cannot be previewed.')).toBeVisible();
    await number.fill('101');
    await reader.getByRole('button', { name: 'Compare builds' }).click();
    await expect(reader.getByText('Report content differs')).toBeVisible();
    await expect(reader.frameLocator('iframe').first().getByRole('heading')).toHaveText('builds/100/index.html');
    await expect(reader.frameLocator('iframe').last().getByRole('heading')).toHaveText('builds/101/index.html');
    await expect(reader.locator('iframe[sandbox=""]')).toHaveCount(2);
    await expect(reader.frameLocator('iframe').last().locator('script')).toHaveCount(0);
    await reader.screenshot({ path: testInfo.outputPath('compare-builds.png'), animations: 'disabled' });
    await reader.getByRole('button', { name: 'Exit comparison' }).click();
    await reader.getByRole('button', { name: 'Go to build' }).click();
    await expect(frame.getByRole('heading')).toHaveText('builds/101/index.html');
    await reader.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).click();
    await reader.getByRole('link', { name: 'builds/101/' }).click();
    await expect(reader.getByRole('link', { name: 'coverage.htm' })).toBeVisible();
    await expect(reader.getByRole('link', { name: 'Open report home' })).toBeVisible();
    await reader.getByRole('row').filter({ hasText: 'index.html' }).getByRole('button', { name: 'Preview report' }).click();
    await number.fill('100');
    await reader.getByRole('button', { name: 'Go to build' }).click();
    await expect(frame.getByRole('heading')).toHaveText('builds/100/index.html');
    await expect(reader).toHaveURL(/dir=builds%2F100%2F&report=index.html/);
    await reader.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).click();
    await reader.getByRole('link', { name: 'Report catalog' }).click();
    await reader.getByRole('button', { name: 'Add favorite · builds/100/index.html' }).click();
    await expect(reader.getByRole('button', { name: 'Remove favorite · builds/100/index.html' })).toBeVisible();
    await reader.getByRole('button', { name: 'Favorites', exact: true }).click();
    await expect(reader.getByText('Reports · 2', { exact: true })).toBeVisible();
    const existing: { items: Grant[] } = await (await page.request.get(grants, { headers })).json();
    const builds = existing.items.find((grant) => grant.pathPrefix === 'builds/');
    expect((await page.request.delete(grants + '/' + builds!.id, { headers })).ok()).toBe(true);
    await reader.reload();
    await reader.getByRole('button', { name: 'Favorites', exact: true }).click();
    await expect(reader.getByText('Reports · 0', { exact: true })).toBeVisible();
    await expect(reader.getByRole('button', { name: 'Open report home' })).toHaveCount(0);
    await expect(reader.getByText('builds/101/')).toHaveCount(0);
    await expect(reader.getByRole('button', { name: 'batch-report-team · Team home' })).toHaveCount(0);
    const cleared = responseFor(reader, 'PUT', '/api/v1/repositories/' + repo.id + '/report-settings');
    await reader.getByRole('button', { name: 'Remove unavailable bookmarks' }).click();
    expect((await cleared).status()).toBe(204);
    await expect(reader.getByText(/No favorites yet/)).toBeVisible();
  } finally {
    await context.close();
  }
});

test('asset review filters expiring holds and inspects duplicate paths across repositories', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const repos: Repository[] = [];
  const data = Buffer.from('shared inventory fixture');
  const path = 'review/bundle.tar';
  for (const name of ['review-snapshot', 'review-mirror']) {
    const response = await page.request.post('/api/v1/repositories', { headers, data: { name, type: 'hosted', format: 'raw' } });
    expect(response.status()).toBe(201);
    repos.push(await response.json());
    expect((await page.request.put('/repository/' + name + '/' + path, { headers, data })).status()).toBe(201);
  }
  const repo = repos[0]!;
  const saved = await page.request.put('/api/v1/repositories/' + repo.id + '/retention/holds', { headers, data: {
    action: 'protect', days: 3, targets: [{ path, sha256: sha256(data), revision: 0 }],
  } });
  expect(saved.status()).toBe(204);
  const policy = await page.request.put('/api/v1/repositories/' + repo.id + '/retention', {
    headers, data: { enabled: true, manualOnly: true, maxAgeDays: 0, keepLastVersions: 0, minSizeBytes: 1 },
  });
  expect(policy.ok()).toBe(true);
  await page.getByRole('link', { name: 'Asset review', exact: true }).click();
  const search = page.getByRole('textbox', { name: 'Search file paths' });
  await search.fill('review/bundle');
  await expect(page.getByRole('link', { name: path })).toHaveCount(1);
  await expect(page.getByText('review-snapshot', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Idle files' }).click();
  await expect(page.getByText('No matching files')).toBeVisible();
  await page.getByRole('button', { name: 'Large files' }).click();
  await expect(page.getByRole('link', { name: path })).toHaveCount(2);
  await page.getByRole('button', { name: 'Duplicate content' }).click();
  await selectOption(page, 'Filter repository', 'review-snapshot');
  await expect(page.getByRole('link', { name: path })).toHaveCount(1);
  await page.getByRole('button', { name: 'View all 2 paths' }).click();
  await expect(page.getByRole('link', { name: path })).toHaveCount(2);
  const all = page.getByRole('checkbox', { name: 'Select page of files' });
  await page.getByRole('checkbox', { name: 'Select review-mirror/' + path }).click();
  const download = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Export selected CSV' }).click();
  const csv = await readFile(await (await download).path(), 'utf8');
  expect(csv).toContain('review-mirror');
  expect(csv).not.toContain('review-snapshot');
  const space = page.getByRole('button', { name: 'Storage analysis' });
  const analysis = page.getByRole('dialog');
  await space.click();
  await expect(analysis.getByText('Used by other paths')).toBeVisible();
  await expect(analysis.getByText('Selected 1 of 2 references')).toBeVisible();
  await analysis.getByRole('button', { name: 'Close', exact: true }).click();
  await all.click();
  await space.click();
  await expect(analysis.getByText('File hold active')).toBeVisible();
  await expect(analysis.getByText('Selected 2 of 2 references')).toBeVisible();
  await expect(analysis.getByText('0 B', { exact: true })).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('storage-analysis.png'), animations: 'disabled' });
  await analysis.getByRole('button', { name: 'Close', exact: true }).click();
  await page.getByRole('button', { name: 'Preview repository cleanup' }).click();
  const dialog = page.getByRole('dialog');
  const queued = page.waitForRequest((req) => req.method() === 'POST' && req.url().endsWith('/jobs'));
  await dialog.getByRole('button', { name: 'Start repository previews' }).click();
  await expect(dialog.getByRole('link', { name: 'View preview job' })).toHaveAttribute('href', /tab=retention&previewJob=/);
  expect((await queued).postDataJSON()).toMatchObject({ kind: 'retention_run', repoId: repo.id, dryRun: true });
  await expect(dialog.getByRole('link', { name: /No policy configured/ })).toBeVisible();
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await page.getByRole('button', { name: 'Bulk protection' }).click();
  await dialog.getByRole('button', { name: 'Change duration' }).click();
  await dialog.getByRole('button', { name: 'Set file hold' }).click();
  await expect(dialog.getByRole('button', { name: 'Confirm hold' })).toHaveCount(2);
  await expect(dialog.getByRole('button', { name: 'Release hold' })).toHaveCount(0);
  await page.screenshot({ path: testInfo.outputPath('review-protection.png') });
  const protection = page.waitForRequest((req) => req.method() === 'PUT' && req.url().endsWith('/retention/holds'));
  await dialog.getByRole('button', { name: 'Confirm hold' }).first().click();
  expect((await protection).postDataJSON()).toMatchObject({ action: 'protect', extendOnly: true });
  await expect(dialog.getByRole('button', { name: 'Confirm hold' })).toHaveCount(1);
  await dialog.getByRole('button', { name: 'Confirm hold' }).click();
  await expect(dialog.getByRole('button', { name: 'Confirm hold' })).toHaveCount(0);
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page.getByText('Selected on this page · 0')).toBeVisible();
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await expect(page.getByText('文件保护中')).toHaveCount(2);
  await page.screenshot({ path: testInfo.outputPath('asset-review.png'), animations: 'disabled' });
  await page.getByRole('link', { name: path }).last().click();
  await expect(page).toHaveURL(/view=tree&path=review%2Fbundle.tar/);
  await expect(page.getByRole('button', { name: '查询文件去留' })).toBeVisible();
});

test('inventory selection spans pages and filtered CSV rejects changes at equal counts', async ({ page }, testInfo) => {
  const entries = process.env.ARKA_CONSOLE_E2E_INVENTORY_SCALE === '1' ? 100_000 : 1005;
  if (entries > 1005) test.setTimeout(180_000);
  const container = process.env.ARKA_CONSOLE_E2E_FIXTURE_DB_CONTAINER ?? '';
  test.skip(!/^arka-console-e2e\.[a-zA-Z0-9]+$/.test(container), 'requires the disposable browser database');
  expect(execFileSync('docker', ['inspect', '--format', '{{index .Config.Labels "arka.console-e2e"}}', container],
    { encoding: 'utf8' }).trim()).toBe('true');
  const sql = (statement: string) => execFileSync('docker', ['exec', container, 'psql', '-XAt', '-v', 'ON_ERROR_STOP=1',
    '-U', 'arka_console_e2e', '-d', 'arka_console_e2e', '-c', statement]);
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'inventory-pages');
  expect((await page.request.put('/repository/' + repo.name + '/seed', { headers, data: 'review paging' })).status()).toBe(201);
  sql(`INSERT INTO assets(id,repo_id,blob_id,path,content_type,size_bytes,sha256,sha1,md5,updated_at,created_at)
     SELECT gen_random_uuid(),a.repo_id,a.blob_id,'inventory/'||lpad(n::text,6,'0')||'.log',a.content_type,a.size_bytes,a.sha256,a.sha1,a.md5,now(),now()
     FROM assets a JOIN repositories r ON a.repo_id=r.id CROSS JOIN generate_series(1,${entries}) n
     WHERE r.name='inventory-pages' AND a.path='seed'`);
  await page.getByRole('link', { name: 'Asset review', exact: true }).click();
  await page.getByRole('button', { name: 'Large files' }).click();
  const search = page.getByRole('textbox', { name: 'Search file paths' });
  await search.fill('inventory/');
  await selectOption(page, 'Filter repository', repo.name);
  const saved = page.getByRole('button', { name: 'Saved filters' });
  const dialog = page.getByRole('dialog');
  await saved.click();
  await dialog.getByRole('textbox', { name: 'Filter name' }).fill('CI outputs');
  await dialog.getByRole('button', { name: 'Save current filters' }).click();
  await expect(dialog.getByText('CI outputs')).toBeVisible();
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await page.reload();
  await saved.click();
  await dialog.getByRole('button', { name: 'Apply', exact: true }).click();
  await expect(search).toHaveValue('inventory/');
  const first = page.getByRole('checkbox', { name: 'Select inventory-pages/inventory/000001.log' });
  await first.click();
  await page.getByRole('button', { name: 'Next', exact: true }).click();
  await page.getByRole('checkbox', { name: 'Select inventory-pages/inventory/000021.log' }).click();
  const selected = page.getByRole('button', { name: 'Review selection · 2' });
  await selected.click();
  await expect(dialog.getByText('inventory-pages/inventory/000001.log')).toBeVisible();
  await expect(dialog.getByText('inventory-pages/inventory/000021.log')).toBeVisible();
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await page.getByRole('button', { name: 'Previous', exact: true }).click();
  await expect(first).toBeChecked();
  const selection = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Export selected CSV' }).click();
  const partial = await readFile(await (await selection).path(), 'utf8');
  expect(partial.trim().split('\r\n')).toHaveLength(3);
  expect(partial).toContain('inventory/000021.log');
  await page.screenshot({ path: testInfo.outputPath('inventory-pages.png'), animations: 'disabled' });
  const full = page.getByRole('button', { name: 'Export all ' + entries + ' results' });
  const download = page.waitForEvent('download', { timeout: 120_000 });
  const started = Date.now();
  await full.click();
  const csv = await readFile(await (await download).path(), 'utf8');
  const lines = csv.trim().split('\r\n');
  expect(lines).toHaveLength(entries + 1);
  expect(new Set(lines.slice(1).map((line) => line.split(',')[1])).size).toBe(entries);
  expect(csv).toContain('inventory/' + String(entries).padStart(6, '0') + '.log');
  if (entries > 1005) console.log('CSV rows, bytes, elapsed ms', entries, Buffer.byteLength(csv), Date.now() - started);
  expect(csv).not.toContain('"seed"');
  let downloads = 0;
  page.on('download', () => { downloads++; });
  await page.route((url) => url.pathname === '/api/v1/asset-review' && url.searchParams.get('offset') === '1000', async (route) => {
    sql(`UPDATE assets SET updated_at=now() WHERE repo_id=(SELECT id FROM repositories WHERE name='inventory-pages') AND path='inventory/000001.log'`);
    await route.continue();
  }, { times: 1 });
  await full.click();
  await expect(page.getByText(/Results changed or rows were missing/)).toBeVisible();
  expect(downloads).toBe(0);
  await expect(selected).toBeVisible();
  await page.getByRole('button', { name: 'Bulk protection' }).click();
  await dialog.getByRole('button', { name: 'Set file hold' }).click();
  const protection = page.waitForRequest((req) => req.method() === 'PUT' && req.url().endsWith('/retention/holds'));
  await dialog.getByRole('button', { name: 'Confirm hold' }).click();
  expect((await protection).postDataJSON()).toMatchObject({
    extendOnly: true, targets: [{ path: 'inventory/000001.log' }, { path: 'inventory/000021.log' }],
  });
  await expect(dialog.getByRole('button', { name: 'Confirm hold' })).toHaveCount(0);
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page.getByText('Selected on this page · 0')).toBeVisible();
  await first.click();
  await expect(page.getByRole('button', { name: 'Review selection · 1' })).toBeVisible();
  await search.fill('inventory/000021');
  await expect(page.getByText('Selected on this page · 0')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Bulk protection' })).toBeDisabled();
  await page.getByRole('button', { name: 'Duplicate content' }).click();
  await search.fill('inventory/');
  const summary = page.waitForRequest((req) => req.url().endsWith('/asset-review/space'));
  await page.getByRole('button', { name: 'Select all ' + entries + ' matches' }).click();
  const request = (await summary).postDataJSON();
  expect(request).toMatchObject({ duplicates: { q: 'inventory/', repoId: repo.id, total: entries, revision: expect.any(String) } });
  expect(request.targets).toBeUndefined();
  await page.getByRole('button', { name: 'Next', exact: true }).click();
  await expect(page.getByRole('checkbox', { name: 'Select inventory-pages/inventory/000021.log' })).toBeChecked();
  await page.getByRole('button', { name: 'Storage analysis' }).click();
  await expect(dialog).toContainText('Selected paths · ' + entries);
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await page.screenshot({ path: testInfo.outputPath('inventory-duplicates.png') });
  await page.getByRole('button', { name: 'Bulk protection' }).click();
  await expect(dialog.getByText('inventory-pages · Paths · ' + entries)).toBeVisible();
  await dialog.getByRole('button', { name: 'Set file hold' }).click();
  await expect(dialog).toContainText('Matching filter · inventory/');
  const held = page.waitForResponse((res) => res.request().method() === 'PUT' && res.url().endsWith('/retention/holds'), { timeout: 60_000 });
  await dialog.getByRole('button', { name: 'Confirm hold' }).click();
  const applied = await held;
  expect(applied.status()).toBe(204);
  expect(applied.request().postDataJSON()).toMatchObject({ action: 'protect', extendOnly: true, duplicates: request.duplicates });
  expect(applied.request().postDataJSON().targets).toBeUndefined();
  expect(sql("SELECT count(*) FROM retention_holds WHERE repo_id=(SELECT id FROM repositories WHERE name='inventory-pages')").toString().trim()).toBe(String(entries));
  await expect(dialog.getByText('File holds updated')).toBeVisible();
  await dialog.getByRole('button', { name: 'Close', exact: true }).click();
  await search.fill('inventory/000021');
  await expect(page.getByText('Selected on this page · 0')).toBeVisible();
});

test('storage maintenance tracks a dry run across navigation without deleting files', async ({ page }, testInfo) => {
  await signIn(page);
  await page.goto('/platform?tab=gc');
  const reclaim = page.getByRole('button', { name: 'Reclaim space' });
  await expect(reclaim).toBeDisabled();
  // Delay the first job read until we leave. The worker and the subsequent receipt are real.
  let release!: () => void;
  const delayed = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/api/v1/jobs/*', async (route) => { await delayed; await route.abort(); }, { times: 1 });
  const posted = page.waitForRequest((req) => req.method() === 'POST' && req.url().endsWith('/api/v1/jobs'));
  await page.getByRole('button', { name: 'Scan unused objects' }).click();
  expect((await posted).postDataJSON()).toMatchObject({ kind: 'blob_gc', dryRun: true, limit: 500 });
  await expect(page.getByRole('status').filter({ hasText: 'Batch limit 500' })).toBeVisible();
  await expect(page.getByText(/The job runs in the background/)).toBeVisible();
  await expect(reclaim).toBeDisabled();
  await page.screenshot({ path: testInfo.outputPath('maintenance-pending.png'), animations: 'disabled' });
  await page.goto('/platform?tab=branding');
  release();
  await page.goto('/platform?tab=gc');
  await expect(page.getByText('Scan complete. No files deleted.')).toBeVisible();
  await expect(page.getByText('Estimated savings')).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('maintenance.png'), animations: 'disabled' });
  if (await page.getByText('No objects to reclaim.').isVisible()) {
    await expect(reclaim).toBeDisabled();
  } else {
    await expect(reclaim).toBeEnabled();
    await reclaim.click();
    await expect(page.getByRole('button', { name: 'Reclaim space' }).last()).toBeDisabled();
    await page.keyboard.press('Escape');
  }
  await page.getByRole('spinbutton', { name: 'Batch Limit' }).fill('10000');
  await expect(page.getByRole('spinbutton', { name: 'Batch Limit' })).toHaveValue('2000');
  await expect(page.getByText('Batch limit changed. Scan again.')).toBeVisible();
  await expect(reclaim).toBeDisabled();
});

test('proxy diagnostics explain cached traffic without probing until requested', async ({ page }, testInfo) => {
  const origin = process.env.ARKA_CONSOLE_E2E_NEXUS_URL ?? '';
  test.skip(!/^http:\/\/127\.0\.0\.1:\d+$/.test(origin), 'requires the disposable upstream fixture');
  const headers = await signIn(page);
  const created = await page.request.post('/api/v1/repositories', { headers, data: {
    name: 'ops-diagnostic', format: 'raw', type: 'proxy', upstream: { url: origin + '/repository/legacy-raw', cacheTtlSeconds: 600 },
  } });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  for (let i = 0; i < 2; i++) {
    const got = await page.request.get('/repository/' + repo.name + '/nexus-smoke/alpha.txt', { headers });
    expect(got.status()).toBe(200);
  }
  let probes = 0;
  page.on('request', (req) => { if (req.url().endsWith('/proxy-diagnostics/check')) probes++; });
  await page.goto('/repositories/' + repo.id + '?tab=settings');
  await expect(page.getByText('50.0%', { exact: true })).toBeVisible();
  expect(probes).toEqual(0);
  await page.getByRole('button', { name: 'Check upstream' }).click();
  await expect(page.getByText('HTTP 404 · Resource not found')).toBeVisible();
  expect(probes).toEqual(1);
  await page.getByRole('heading', { name: 'Proxy diagnostics' }).scrollIntoViewIfNeeded();
  await page.screenshot({ path: testInfo.outputPath('proxy-diagnostics.png'), animations: 'disabled' });
  await page.goto('/platform?tab=outbound-proxy');
  await page.getByRole('button', { name: 'Configure ' + repo.name }).click();
  const policy = page.getByRole('dialog');
  await policy.getByRole('radio', { name: /Follow System Proxy/ }).click();
  await policy.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(policy).toBeHidden();
  await expect(page.getByRole('listitem').filter({ hasText: repo.name })).toContainText('Follow System Proxy');
  const updated = await page.request.get('/api/v1/repositories/' + repo.id, { headers });
  expect((await updated.json()).proxyPolicy.outboundProxyMode).toBe('inherit');
});

test('file deletion explains build references and rejects a replacement', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const response = await page.request.post('/api/v1/repositories', { headers, data: {
    name: 'ops-impact', type: 'hosted', format: 'raw', writePolicy: 'allow',
  } });
  expect(response.status()).toBe(201);
  const repo: Repository = await response.json();
  const path = 'ci/version.bin';
  const sharedRepo = await createRawRepository(page, 'impact-shared');
  expect((await page.request.put('/repository/' + sharedRepo.name + '/copy.bin', { headers, data: 'before' })).status()).toBe(201);
  const file = '/repository/' + repo.name + '/' + path;
  for (const key of [path, 'ci/copy.bin']) {
    expect((await page.request.put('/repository/' + repo.name + '/' + key, { headers, data: 'before' })).status()).toBe(201);
  }
  const build = await page.request.post('/api/v1/builds', { headers, data: {
    name: 'ops-build', number: '11', status: 'success', artifacts: [{ repositoryId: repo.id, path }],
  } });
  expect(build.status()).toBe(201);
  await page.goto('/repositories/' + repo.id + '?view=tree&path=' + encodeURIComponent(path));
  await page.getByRole('button', { name: 'Delete', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Delete Asset' });
  await expect(dialog.getByText('impact-shared', { exact: true })).toBeVisible();
  const buildLink = dialog.getByRole('link', { name: 'ops-build · 11' });
  await expect(buildLink).toBeVisible();
  const opened = page.waitForEvent('popup');
  await buildLink.click();
  const linkedBuild = await opened;
  await expect(linkedBuild.getByRole('heading', { name: 'ops-build', exact: true })).toBeVisible();
  await linkedBuild.close();
  await expect(dialog).toBeVisible();
  await expect(dialog.getByText('ci/copy.bin', { exact: true })).toBeVisible();
  const remove = dialog.getByRole('button', { name: 'Delete', exact: true });
  await expect(remove).toBeDisabled();
  await dialog.getByRole('switch').click();
  await page.screenshot({ path: testInfo.outputPath('file-impact.png'), animations: 'disabled' });
  expect((await page.request.put(file, { headers, data: 'after' })).status()).toBe(201);
  const conflict = responseFor(page, 'DELETE', /\/assets$/);
  await remove.click();
  expect((await conflict).status()).toBe(409);
  await expect(remove).toBeDisabled();
  expect(await (await page.request.get(file, { headers })).text()).toBe('after');
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await page.reload();
  await page.getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(dialog.getByText('Build relationships · 0')).toBeVisible();
  await remove.click();
  await expect(dialog).toBeHidden();
  expect((await page.request.get(file, { headers })).status()).toBe(404);
});

test('manual recycle bin protects a file and a reviewed directory', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'manual-recovery');
  const endpoint = '/api/v1/repositories/' + repo.id;
  const root = '/repository/' + repo.name + '/';
  for (const name of ['one.bin', 'pkg/a.txt', 'pkg/b.txt']) {
    expect((await page.request.put(root + name, { headers, data: name })).status()).toBe(201);
  }
  const policy = await page.request.put(endpoint + '/retention', { headers, data: {
    enabled: true, manualOnly: true, maxAgeDays: 0, keepLastVersions: 0, pathPrefix: 'ci/', minSizeBytes: 1,
  } });
  expect(policy.ok()).toBe(true);
  const saved = await page.request.put(endpoint + '/retention/recovery', {
    headers, data: { days: 7, expectedUpdatedAt: (await policy.json()).updatedAt },
  });
  expect(saved.ok()).toBe(true);
  const assets = '/repositories/' + repo.id + '?view=tree&path=';
  await page.goto(assets + 'one.bin');
  await page.getByRole('button', { name: 'Delete', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('recycle bin for 7 days');
  const move = dialog.getByRole('button', { name: 'Move to recycle bin' });
  await move.click();
  await expect(dialog).toBeHidden();
  expect((await page.request.get(root + 'one.bin', { headers })).status()).toBe(404);
  await page.goto(assets + 'pkg%2Fa.txt');
  await page.getByRole('button', { name: /^Delete directory pkg\/?$/ }).click();
  await expect(dialog).toContainText('recycle bin for 7 days');
  await dialog.getByPlaceholder('pkg', { exact: true }).fill('pkg');
  expect((await page.request.put(root + 'pkg/added.txt', { headers, data: 'added' })).status()).toBe(201);
  const conflict = responseFor(page, 'POST', endpoint + '/directories/delete');
  await move.click();
  expect((await conflict).status()).toBe(409);
  await expect(move).toBeDisabled();
  await dialog.getByRole('button', { name: /preview/i }).last().click();
  await expect(dialog.getByText('pkg/added.txt', { exact: true })).toBeVisible();
  await dialog.getByPlaceholder('pkg', { exact: true }).fill('pkg');
  await page.screenshot({ path: testInfo.outputPath('manual-directory.png') });
  await move.click();
  await expect(dialog).toBeHidden();
  await page.getByRole('button', { name: 'Recycle bin', exact: true }).click();
  await expect(dialog).toContainText('Manual file deletion');
  await expect(dialog).toContainText('Manual directory deletion');
  await expect(dialog.getByRole('button', { name: 'Preview restore' })).toHaveCount(2);
  await dialog.getByRole('button', { name: 'Preview restore' }).first().click();
  await expect(dialog.getByText('pkg/added.txt', { exact: true })).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath('manual-bin.png') });
  await dialog.getByRole('switch').click();
  await dialog.getByRole('button', { name: 'Confirm restore' }).click();
  await expect(dialog).not.toContainText('Manual directory deletion');
  await expect(dialog).toContainText('Manual file deletion');
  expect(await (await page.request.get(root + 'pkg/added.txt', { headers })).text()).toBe('added');
  expect((await page.request.get(root + 'one.bin', { headers })).status()).toBe(404);
  await dialog.getByRole('button', { name: 'Preview restore' }).click();
  await dialog.getByRole('switch').click();
  await dialog.getByRole('button', { name: 'Confirm restore' }).click();
  await expect(dialog).toContainText('No batches available to restore');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('button', { name: 'Recycle bin', exact: true })).toBeVisible();
  expect(await (await page.request.get(root + 'one.bin', { headers })).text()).toBe('one.bin');
});

test('Maven recycle bin previews snapshot index changes and leaves a newer index untouched', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const created = await page.request.post('/api/v1/repositories', { headers, data: {
    name: 'smoke-snapshot-bin', format: 'maven', type: 'hosted', writePolicy: 'allow_once',
  } });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  const endpoint = '/api/v1/repositories/' + repo.id + '/retention';
  const prefix = 'org/example/demo/1.0-SNAPSHOT/';
  const base = '/repository/' + repo.name + '/' + prefix;
  const name = 'demo-1.0-20261222.010000-1.jar';
  const meta = 'maven-metadata.xml';
  expect((await page.request.put(base + name, { headers, data: 'snapshot' })).status()).toBe(201);
  const policy = await page.request.put(endpoint, { headers, data: {
    enabled: true, manualOnly: true, maxAgeDays: 0, keepLastVersions: 0, pathPrefix: prefix, minSizeBytes: 1,
  } });
  expect(policy.ok()).toBe(true);
  expect((await page.request.put(endpoint + '/recovery', { headers, data: {
    expectedUpdatedAt: (await policy.json()).updatedAt, days: 3,
  } })).ok()).toBe(true);
  const sweep = async () => {
    const preview = await page.request.post(endpoint + '/run', { headers, data: { dryRun: true } });
    const plan = await preview.json();
    expect(plan.deletedAssets).toBe(1);
    const executed = await page.request.post(endpoint + '/run', { headers, data: { dryRun: false, planId: plan.planId } });
    expect(executed.ok()).toBe(true);
  };
  const dialog = page.getByRole('dialog');
  const review = async () => {
    await page.goto('/repositories/' + repo.id);
    await page.getByRole('button', { name: 'Recycle bin', exact: true }).click();
    await dialog.getByRole('button', { name: 'Preview restore' }).click();
  };
  await sweep();
  await review();
  await expect(dialog).toContainText('Index or checksum files to rebuild · 1');
  await expect(dialog).toContainText(name);
  await page.screenshot({ path: testInfo.outputPath('snapshot-rebuild.png') });
  await dialog.getByRole('switch').click();
  await dialog.getByRole('button', { name: 'Confirm restore' }).click();
  await expect(dialog).toContainText('No batches available to restore');
  expect(await (await page.request.get(base + meta, { headers })).text()).toContain('1.0-20261222.010000-1');
  await sweep();
  const changed = '<metadata><version>1.0-SNAPSHOT</version></metadata>';
  expect((await page.request.put(base + meta, { headers, data: changed })).status()).toBe(201);
  await review();
  await expect(dialog.getByRole('alert')).toContainText(prefix + meta);
  await expect(dialog.getByRole('button', { name: 'Confirm restore' })).toHaveCount(0);
  expect(await (await page.request.get(base + meta, { headers })).text()).toBe(changed);
  await page.screenshot({ path: testInfo.outputPath('snapshot-conflict.png') });
});

test('npm recycle bin keeps the package index, search and tags in sync with tarball availability', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const created = await page.request.post('/api/v1/repositories', { headers, data: {
    name: 'smoke-npm-bin', format: 'npm', type: 'hosted', writePolicy: 'allow_once',
  } });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  const pkg = '@team/recovery';
  const archive = pkg + '/-/recovery-1.0.0.tgz';
  const base = '/repository/' + repo.name + '/';
  const endpoint = '/api/v1/repositories/' + repo.id;
  const upload = await page.request.put(base + pkg, { headers, data: {
    name: pkg, 'dist-tags': { latest: '1.0.0' },
    versions: { '1.0.0': { name: pkg, version: '1.0.0', license: 'MIT' } },
    _attachments: { 'recovery-1.0.0.tgz': { data: Buffer.from('npm recovery').toString('base64') } },
  } });
  expect(upload.ok()).toBe(true);
  const get = (path: string) => page.request.get(base + path, { headers });
  const tags = '-/package/' + pkg + '/dist-tags';
  const search = '-/v1/search?text=recovery';
  expect(await (await get(tags)).json()).toMatchObject({ latest: '1.0.0' });
  expect(await (await get(search)).json()).toMatchObject({ total: 1 });
  const policy = await page.request.put(endpoint + '/retention', { headers, data: {
    enabled: true, manualOnly: true, maxAgeDays: 0, keepLastVersions: 0, pathPrefix: pkg + '/-/', minSizeBytes: 1,
  } });
  expect(policy.ok()).toBe(true);
  expect((await page.request.put(endpoint + '/retention/recovery', { headers, data: {
    expectedUpdatedAt: (await policy.json()).updatedAt, days: 7,
  } })).ok()).toBe(true);
  await page.goto('/repositories/' + repo.id + '?view=tree&path=' + encodeURIComponent(archive));
  await page.getByRole('button', { name: 'Delete', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('button', { name: 'Move to recycle bin' }).click();
  await expect(dialog).toBeHidden();
  for (const path of [pkg, tags, archive]) expect((await get(path)).status()).toBe(404);
  expect(await (await get(search)).json()).toMatchObject({ total: 0 });
  await page.getByRole('button', { name: 'System Theme', exact: true }).click();
  await page.getByRole('button', { name: 'Light Theme', exact: true }).click();
  await page.getByRole('button', { name: '切换为简体中文' }).click();
  await page.getByRole('button', { name: '回收站', exact: true }).click();
  await dialog.getByRole('button', { name: '预演恢复' }).click();
  await expect(dialog).toContainText('恢复 1 个文件');
  await expect(page.getByText('Moved to the recycle bin for 7 days.')).toBeHidden();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(dialog).toContainText(archive);
  await expect.poll(() => dialog.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  await page.screenshot({ path: testInfo.outputPath('npm-restore-mobile.png'), animations: 'disabled' });
  await dialog.getByRole('switch').click();
  await dialog.getByRole('button', { name: '确认恢复' }).click();
  await expect(dialog).toContainText('暂无可恢复的批次');
  expect(await (await get(archive)).text()).toBe('npm recovery');
  expect(await (await get(tags)).json()).toMatchObject({ latest: '1.0.0' });
  expect(await (await get(search)).json()).toMatchObject({ total: 1 });
  expect(await (await get(pkg)).json()).toMatchObject({ versions: { '1.0.0': { license: 'MIT' } } });
});

test('OCI recycle bin restores only reviewed tags and rejects a missing shared layer', async ({ page }, testInfo) => {
  const headers = await signIn(page);
  const name = 'oci-recovery';
  const created = await page.request.post('/api/v1/repositories', { headers, data: { name, format: 'oci', type: 'hosted' } });
  expect(created.status()).toBe(201);
  const repo: Repository = await created.json();
  const endpoint = '/api/v1/repositories/' + repo.id;
  const policy = await page.request.put(endpoint + '/retention', { headers, data: {
    enabled: true, manualOnly: true, maxAgeDays: 0, keepLastVersions: 0, minSizeBytes: 1,
  } });
  expect(policy.ok()).toBe(true);
  expect((await page.request.put(endpoint + '/retention/recovery', { headers, data: {
    expectedUpdatedAt: (await policy.json()).updatedAt, days: 7,
  } })).ok()).toBe(true);
  const image = 'team/service';
  const base = '/v2/' + name + '/' + image + '/';
  const data = 'layer';
  const digest = 'sha256:' + sha256(data);
  const uploadLayer = async () => {
    const uploaded = await page.request.post(base + 'blobs/uploads/?digest=' + digest, { headers, data });
    expect(uploaded.status()).toBe(201);
  };
  await uploadLayer();
  const manifest = 'application/vnd.oci.image.manifest.v1+json';
  const index = 'application/vnd.oci.image.index.v1+json';
  const child = JSON.stringify({ schemaVersion: 2, layers: [{ digest, size: data.length }] });
  const childDigest = 'sha256:' + sha256(child);
  const root = JSON.stringify({ schemaVersion: 2, manifests: [{ digest: childDigest, size: child.length, mediaType: manifest }] });
  for (const tag of [childDigest, 'one', 'two', 'stable']) {
    const leaf = tag === childDigest;
    const res = await page.request.put(base + 'manifests/' + tag, {
      headers: { ...headers, 'Content-Type': leaf ? manifest : index }, data: leaf ? child : root,
    });
    expect(res.status()).toBe(201);
  }
  await page.goto('/repositories/' + repo.id + '?view=images');
  await page.getByRole('button', { name: image, exact: true }).click();
  await page.getByRole('button', { name: 'Select tags', exact: true }).click();
  for (const tag of ['one', 'two']) await page.getByRole('button', { name: 'Select tag ' + tag, exact: true }).click();
  await page.getByRole('button', { name: 'Preview (2)', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByText(/Dependency check · Manifests 2 · Layers 1/)).toHaveCount(2);
  await expect(dialog).toContainText('recycle bin for 7 days');
  await dialog.getByRole('textbox').fill(image);
  await dialog.getByRole('switch', { name: /checked the tags/ }).click();
  await page.screenshot({ path: testInfo.outputPath('oci-reviewed.png'), animations: 'disabled' });
  await dialog.getByRole('button', { name: 'Move 2 tags to recycle bin' }).click();
  await expect(dialog).toBeHidden();
  expect((await page.request.get(base + 'manifests/one', { headers })).status()).toBe(404);
  expect(await (await page.request.get(base + 'manifests/stable', { headers })).text()).toBe(root);
  const remove = await page.request.delete(endpoint + '/assets', { headers, params: { path: 'blobs/' + sha256(data) } });
  expect(remove.ok()).toBe(true);
  await page.getByRole('button', { name: 'Recycle bin', exact: true }).click();
  await expect(dialog).toContainText('Tag batch deletion');
  await dialog.getByRole('button', { name: 'Preview restore' }).click();
  await expect(dialog.getByRole('alert')).toContainText('Repair dependencies');
  await expect(dialog).toContainText(digest);
  await expect(dialog.getByRole('button', { name: 'Confirm restore' })).toHaveCount(0);
  await page.screenshot({ path: testInfo.outputPath('oci-missing.png'), animations: 'disabled' });
  await uploadLayer();
  await dialog.getByRole('button', { name: 'Preview restore' }).click();
  await expect(dialog).toContainText('Dependency check · Manifests 2 · Layers 1');
  await dialog.getByRole('switch').click();
  await dialog.getByRole('button', { name: 'Confirm restore' }).click();
  await expect(dialog).toContainText('No batches available to restore');
  await page.keyboard.press('Escape');
  for (const tag of ['one', 'two', 'stable']) {
    expect(await (await page.request.get(base + 'manifests/' + tag, { headers })).text()).toBe(root);
  }
});

test('admin navigation keeps controls inside the viewport across themes', async ({ page }, testInfo) => {
  test.setTimeout(150_000);
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'layout-duplicates');
  for (const version of ['one', 'two']) {
    const path = 'reports/' + version + '/' + 'a'.repeat(96) + '/reports/' + 'b'.repeat(96) + '/index.html';
    expect((await page.request.put('/repository/' + repo.name + '/' + path, { headers, data: 'same report' })).status()).toBe(201);
  }
  const repository = '/repositories/' + repo.id;
  const routes = ['/', '/repositories', '/builds', '/search', '/storage-pools', '/retention', '/recycle-bin', '/jobs',
    '/migrations?tab=jobs',
    ...['assets', 'html', 'snippets', 'security', 'retention', 'settings'].map((tab) => repository + '?tab=' + tab),
    repository + '?tab=html&dir=reports%2F', repository + '?tab=html&catalog=1',
    '/migrations', '/audits', '/public',
    ...['health', 'routing', 'outbound-proxy', 'gc', 'keys', 'webhooks', 'branding'].map((tab) => '/platform?tab=' + tab),
    ...['tokens', 'selectors', 'teams', 'users', 'review', 'sso', 'workload-oidc'].map((tab) => '/access?tab=' + tab),
    ...['expiring', 'idle', 'duplicates', 'large'].map((view) => '/asset-review?view=' + view)];
  // Wait for lazy chunks and API data, not just the application shell.
  const requests = new Set<import('@playwright/test').Request>();
  page.on('request', (request) => {
    if (['fetch', 'xhr', 'script'].includes(request.resourceType())) requests.add(request);
  });
  page.on('requestfinished', (request) => requests.delete(request));
  page.on('requestfailed', (request) => requests.delete(request));
  const settled = async () => {
    await expect(page.getByTestId('route-fallback')).toHaveCount(0);
    await expect.poll(() => requests.size).toBe(0);
    await page.evaluate(() => document.fonts.ready.then(() => undefined));
  };
  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(error.message));
  for (const size of browserSizes) {
    const [width, , theme] = size;
    await setBrowserSize(page, size);
    for (const route of routes) {
      await page.goto(route);
      const main = page.locator('main').first();
      await expect(main.locator('h1').first()).toBeVisible();
      await expect(page).toHaveURL((url) => url.pathname + url.search === route);
      await expect(page.getByTestId('theme-toggle').first()).toHaveAttribute('data-theme-mode', theme);
      if (route === '/asset-review?view=duplicates') await expect(main.getByRole('checkbox').nth(1)).toBeVisible();
      if (route === '/access?tab=users') {
        const access = main.getByRole('button', { name: '仓库权限' }).first();
        await expect(access).toBeVisible();
        expect(await access.evaluate((button) => button.getBoundingClientRect().right <= innerWidth)).toBe(true);
      }
      if (route.startsWith(repository)) await expect(main.getByRole('tabpanel').first()).toBeVisible();
      if (route.endsWith('?tab=security')) await expect(main.getByRole('tablist').nth(1)).toBeVisible();
      if (route.endsWith('?tab=settings')) await expect(main.getByText('允许匿名只读访问', { exact: true })).toBeVisible();
      if (route.endsWith('?tab=retention')) await expect(main.getByText('仓库留存与清理策略', { exact: true })).toBeVisible();
      if (route.endsWith('?tab=snippets')) await expect(main.locator('pre').first()).toBeVisible();
      await settled();
      const name = (width === 390 ? 'mobile' : theme) + '-' + (route.replace(repository, '/detail').slice(1).replace(/[?=&]/g, '-') || 'overview');
      await page.screenshot({ path: testInfo.outputPath(name + '.png'), animations: 'disabled' });
      const clipped = await main.evaluate((node) => [...node.querySelectorAll<HTMLElement>('[role="tabpanel"], .lin-toolbar, .lin-page-title, .lin-tabs, .lin-search, .overflow-x-auto')]
        .filter((el) => el.clientWidth && el.scrollWidth > el.clientWidth + 2)
        .map((el) => [el.getAttribute('role') || el.className.split(' ')[0], el.scrollWidth - el.clientWidth]));
      expect.soft(clipped, name).toEqual([]);
      if (route.endsWith('?tab=security')) {
        const tabs = main.getByRole('tablist').nth(1).getByRole('tab');
        await expect(tabs.first()).toBeVisible();
        for (let i = 1; i < await tabs.count(); i++) {
          await tabs.nth(i).click();
          await expect(tabs.nth(i)).toHaveAttribute('aria-selected', 'true');
          await settled();
          await page.screenshot({ path: testInfo.outputPath(name + '-' + i + '.png'), animations: 'disabled' });
        }
      }
      expect.soft(await main.evaluate((node) => node.scrollWidth - node.clientWidth), name).toBeLessThanOrEqual(1);
      expect.soft(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), name).toBeTruthy();
    }
  }
  expect(errors).toEqual([]);
});

test('private report returns to its own directory after a simulated OIDC callback', async ({ page, browser }) => {
  const headers = await signIn(page);
  const repo = await createRawRepository(page, 'directory-sso');
  const upload = await page.request.put('/repository/' + repo.name + '/ci/report.html', {
    headers, data: '<h1>Private build results</h1>',
  });
  expect(upload.status()).toBe(201);
  const context = await browser.newContext({ baseURL: process.env.ARKA_CONSOLE_E2E_URL, locale: 'en-US' });
  const reader = await context.newPage();
  try {
    // Only the identity provider flow is stubbed. Arka issues the session and checks report access.
    await reader.route('**/api/v1/auth/oidc/providers', (route) => route.fulfill({
      json: { total: 1, items: [{ id: 'fixture', name: 'fixture', enabled: true }] },
    }));
    await reader.route('**/api/v1/auth/oidc/fixture/start', (route) => route.fulfill({
      json: { authorizationUrl: '/auth/oidc/callback?code=fixture&state=example', state: 'example' },
    }));
    await reader.route('**/api/v1/auth/oidc/fixture/callback', async (route) => {
      expect(route.request().postDataJSON()).toMatchObject({ code: 'fixture', state: 'example' });
      const session = await reader.request.post('/api/v1/auth/login', { data: { username: 'admin', password: adminPassword } });
      expect(session.ok()).toBeTruthy();
      await route.fulfill({ json: await session.json() });
    });
    const index = '/directory/' + repo.id + '?tab=html&dir=ci%2F&report=report.html';
    await reader.goto(index);
    await reader.getByRole('button', { name: 'Continue with fixture' }).click();
    await expect(reader).toHaveURL((url) => url.pathname + url.search === index);
    await expect(reader.frameLocator('iframe').getByRole('heading')).toHaveText('Private build results');
    const other = await context.newPage();
    await other.goto('/');
    await other.getByRole('button', { name: 'Sign Out', exact: true }).click();
    await expect(reader.getByRole('button', { name: 'Sign In' })).toBeVisible();
    await expect(reader.locator('iframe')).toHaveCount(0);
  } finally { await context.close(); }
});
