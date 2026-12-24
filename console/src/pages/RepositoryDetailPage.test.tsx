// @vitest-environment happy-dom
import * as Tabs from '@radix-ui/react-tabs';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, Route, Routes, useNavigate } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { client } from '../client/client.gen';
import type { Asset, AssetDeleteImpact, AssetDetailResponse, Repository, RetentionPolicy } from '../client/types.gen';
import { AppErrorBoundary } from '../components/ui/AppErrorBoundary';
import { Button } from '../components/ui/Button';
import { ToastProvider } from '../components/ui/Toast';
import { I18nProvider } from '../lib/i18n';
import { ThemeProvider } from '../lib/theme';
import { RepositoryDetailPage } from './RepositoryDetailPage';

const settingsLoad = vi.hoisted(() => {
  let resolve!: () => void;
  const gate = new Promise<void>((complete) => { resolve = complete; });
  return { gate, resolve, attempts: 0 };
});

const securityLoad = vi.hoisted(() => ({ attempts: 0 }));

vi.mock('../lib/auth', () => ({
  useAuth: () => ({ principal: { authenticated: true, role: 'admin' } }),
}));

vi.mock('../components/RepositorySecurityTab', () => ({
  get RepositorySecurityTab() {
    securityLoad.attempts++;
    throw new Error('Security chunk unavailable');
  },
}));

vi.mock('./repositories/RepositorySettingsTab', async () => {
  await settingsLoad.gate;
  return {
    get RepositorySettingsTab() {
      if (++settingsLoad.attempts === 1) throw new Error('Settings chunk unavailable');
      return () => <Tabs.Content value="settings">Settings recovered</Tabs.Content>;
    },
  };
});

const now = '2026-01-01T00:00:00Z';
const sharedPath = 'shared.txt';
const currentPath = 'current.txt';
const storedConfig = client.getConfig();
let container: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
let queryClient: QueryClient;
let detailRequests: string[];
let deleteRequests: string[];
let invalidPreview: boolean;

function repository(id: string): Repository {
  return {
    id, name: `Repository ${id}`, format: 'raw', type: 'hosted', description: '', endpointUrl: '',
    allowedActions: ['read', 'write', 'admin'], anonymousRead: false, assetCount: 2,
    createdAt: now, updatedAt: now, memberIds: [], online: true, poolId: 'pool',
    quotaBytes: 0, quotaStatus: 'unlimited', quotaUsagePercent: 0, quotaWarnPercent: 0,
    totalBytes: 4, writePolicy: 'allow',
  };
}

function asset(repoId: string, path: string): Asset {
  return {
    id: `${repoId}:${path}`, repoId, path, contentType: 'text/plain', sizeBytes: 2,
    downloadCount: 0, downloadUrl: '', md5: '', sha1: '', sha256: '', sha512: '', origin: 'upload',
    uploader: '', uploaderIp: '', createdAt: now, updatedAt: now,
  };
}

function fixtureAPI(request: Request) {
  const url = new URL(request.url);
  const [, , , , repoId = '', area, operation] = url.pathname.split('/');
  const path = url.searchParams.get('path') ?? '';
  const files = repoId === 'a' ? [asset(repoId, sharedPath)] : [asset(repoId, currentPath), asset(repoId, sharedPath)];

  if (repoId && !area) return Response.json(repository(repoId));
  if (request.method === 'DELETE' && area === 'assets') {
    expect(url.searchParams.get('expectedSha256')).toBe(repoId.repeat(64));
    deleteRequests.push(`${repoId}:${path}`);
    return new Response(null, { status: 204 });
  }
  if (area === 'assets' && operation === 'delete-impact') {
    return Response.json({
      path, sha256: invalidPreview ? '' : repoId.repeat(64), sizeBytes: 2, detailed: true, held: false,
      otherPaths: 0, siblings: 0, namedReferences: 0, relatedPaths: [], items: [], total: 0,
    } satisfies AssetDeleteImpact);
  }
  if (area === 'assets' && operation === 'detail') {
    detailRequests.push(`${repoId}:${path}`);
    const detail: AssetDetailResponse = {
      asset: asset(repoId, path), filename: path, repoName: repository(repoId).name, format: 'raw',
      repoType: 'hosted', downloadPath: `/repository/${repoId}/${path}`, siblingAssets: [], usageSnippets: [],
      security: {
        criticalCount: 0, highCount: 0, lowCount: 0, mediumCount: 0, latestScanStatus: '',
        quarantineReason: '', quarantined: false, sbomCount: 0, verifiedSignatures: 0,
      },
    };
    return Response.json(detail);
  }
  if (area === 'retention') {
    return Response.json({
      id: 'policy', repoId, createdAt: now, updatedAt: now, maxAgeDays: 5000,
      keepLastVersions: 5, pathPrefix: '', enabled: true, versionGrouping: 'asset',
    } satisfies RetentionPolicy);
  }
  if (operation === 'tree') {
    return Response.json({
      files, directories: [], prefix: '', totalEntries: files.length, nextCursor: '', hasMore: false,
    });
  }
  return Response.json({ items: area === 'assets' ? files : [], total: area === 'assets' ? files.length : 0 });
}

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  localStorage.setItem('arka_locale', 'en-US');
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 60_000 } } });
  for (const id of ['a', 'b']) queryClient.setQueryData(['repository', id], repository(id));
  detailRequests = [];
  deleteRequests = [];
  invalidPreview = false;
  client.setConfig({
    baseUrl: 'https://registry.test',
    fetch: async (request) => fixtureAPI(request instanceof Request ? request : new Request(request)),
  });
});

afterEach(async () => {
  await act(async () => root.unmount());
  queryClient.clear();
  container.remove();
  localStorage.removeItem('arka_locale');
  client.setConfig(storedConfig);
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function HistoryControls() {
  const navigate = useNavigate();
  return (
    <>
      <Button onClick={() => void navigate(-1)}>Back in history</Button>
      <Button onClick={() => void navigate(1)}>Forward in history</Button>
    </>
  );
}

async function renderPage(url = `/repositories/a?path=${sharedPath}`) {
  await act(async () => root.render(
    <MemoryRouter initialEntries={[url, '/repositories/b']} initialIndex={0}>
      <ThemeProvider>
        <I18nProvider>
          <AppErrorBoundary>
            <QueryClientProvider client={queryClient}>
              <ToastProvider>
                <HistoryControls />
                <Routes>
                  <Route path="/repositories/:id" element={<RepositoryDetailPage />} />
                </Routes>
              </ToastProvider>
            </QueryClientProvider>
          </AppErrorBoundary>
        </I18nProvider>
      </ThemeProvider>
    </MemoryRouter>,
  ));
}

const button = (label: string, scope: ParentNode = container) =>
  [...scope.querySelectorAll('button')].find((element) => element.textContent?.trim() === label);

async function click(element: HTMLElement | null | undefined) {
  if (!element) throw new Error('Missing control');
  await act(async () => element.click());
}

async function selectTab(id: string) {
  const tab = container.querySelector<HTMLElement>(`[role="tab"][id$="-trigger-${id}"]`);
  if (!tab) throw new Error(`Missing tab ${id}`);
  await act(async () => tab.dispatchEvent(new MouseEvent('mousedown', { bubbles: true })));
  expect(tab.getAttribute('aria-selected')).toBe('true');
}

async function waitForUI(check: () => void) {
  await vi.waitFor(async () => {
    await act(async () => {});
    check();
  });
}

it('discards the old delete confirmation and asset selection when history changes repository', async () => {
  await renderPage();
  await waitForUI(() => expect(button('Delete')).toBeDefined());
  await click(button('Delete'));
  const dialog = () => document.querySelector('[role="dialog"]');
  expect(dialog()?.textContent).toContain(sharedPath);

  await click(button('Forward in history'));
  await waitForUI(() => {
    expect(dialog()).toBeNull();
    expect(detailRequests).toContain(`b:${currentPath}`);
  });
  expect(detailRequests).not.toContain(`b:${sharedPath}`);
  expect(deleteRequests).toEqual([]);

  await click(button('Back in history'));
  await waitForUI(() => expect(button('Delete')).toBeDefined());
  expect(dialog()).toBeNull();
  await click(button('Delete'));
  await waitForUI(() => expect(button('Delete', dialog() ?? document)?.disabled).toBe(false));
  await click(button('Delete', dialog() ?? document));
  await waitForUI(() => expect(deleteRequests).toEqual([`a:${sharedPath}`]));
});

it('keeps assets visible when a departed tab fails to load and retries the tab in place', async () => {
  vi.spyOn(console, 'error').mockImplementation(() => {});
  await renderPage();
  await selectTab('settings');
  await vi.waitFor(() => expect(container.querySelector('[data-testid="route-fallback"]')).not.toBeNull());
  await selectTab('assets');
  await act(async () => settingsLoad.resolve());
  await waitForUI(() => expect(settingsLoad.attempts).toBe(1));
  await waitForUI(() => expect(button('Delete')).toBeDefined());
  expect(container.textContent).toContain('Repository a');
  expect(container.querySelector('[role="alert"]')).toBeNull();
  expect(container.textContent).not.toContain('The console encountered an unexpected error');

  await selectTab('settings');
  await waitForUI(() => expect(container.querySelector('[role="alert"]')?.textContent).toContain('This tab failed'));
  expect(container.textContent).toContain('Repository a');
  await click(button('Retry'));
  await waitForUI(() => expect(container.textContent).toContain('Settings recovered'));
  expect(settingsLoad.attempts).toBe(2);
});

it('offers a page reload when a tab still fails after retry and keeps repository navigation usable', async () => {
  vi.spyOn(console, 'error').mockImplementation(() => {});
  const reload = vi.spyOn(window.location, 'reload').mockImplementation(() => {});
  await renderPage();
  await selectTab('security');
  await waitForUI(() => expect(button('Reload page')).toBeDefined());
  expect(securityLoad.attempts).toBe(1);

  await click(button('Retry'));
  await waitForUI(() => {
    expect(securityLoad.attempts).toBe(2);
    expect(button('Reload page')).toBeDefined();
  });
  expect(reload).not.toHaveBeenCalled();

  await selectTab('assets');
  await waitForUI(() => expect(button('Delete')).toBeDefined());
  expect(container.querySelector('[role="alert"]')).toBeNull();

  await selectTab('security');
  await waitForUI(() => expect(button('Reload page')).toBeDefined());
  expect(container.textContent).toContain('Repository a');
  await click(button('Reload page'));
  expect(reload).toHaveBeenCalledTimes(1);
});

it('announces a saved retention age above the input default within its spinbutton range', async () => {
  await renderPage('/repositories/a?tab=retention');
  const savedAge = () => container.querySelector<HTMLInputElement>('[role="spinbutton"][aria-valuenow="5000"]');
  await waitForUI(() => expect(savedAge()?.value).toBe('5000'));
  expect(savedAge()?.getAttribute('aria-valuemin')).toBe('0');
  expect(savedAge()?.getAttribute('aria-valuemax')).toBe('5000');
});

it('previews a fresh template without persisting or executing it', async () => {
  let writes = 0;
  let previews = 0;
  let policy: RetentionPolicy | null = null;
  client.setConfig({ fetch: async (request) => {
    const req = request instanceof Request ? request : new Request(request);
    const url = new URL(req.url);
    if (url.pathname.endsWith('/retention')) {
      if (req.method === 'PUT') {
        writes++;
        expect(await req.json()).toMatchObject({ enabled: false, createOnly: true, maxAgeDays: 90, keepLastVersions: 20 });
        policy = { id: 'policy', repoId: 'a', enabled: false, createdAt: now, updatedAt: now,
          maxAgeDays: 90, keepLastVersions: 20, versionGrouping: 'asset', pathPrefix: '' };
      }
      return policy ? Response.json(policy) : Response.json({ detail: 'Not found' }, { status: 404 });
    }
    if (url.pathname.endsWith('/retention/run')) {
      expect(await req.json()).toMatchObject({ dryRun: true, draft: { enabled: false, maxAgeDays: 90, keepLastVersions: 20 } });
      previews++;
      return Response.json({ dryRun: true, deletedPaths: [], evaluatedCount: 2, reclaimedBytes: 0, deletedAssets: 0 });
    }
    return fixtureAPI(req);
  } });
  await renderPage('/repositories/a?tab=retention');
  const template = () => [...container.querySelectorAll('button')].find((el) => el.textContent?.startsWith('Clean up old Raw files'));
  await waitForUI(() => expect(template()?.disabled).toBe(false));
  await click(template());
  await waitForUI(() => expect(container.querySelector('[role=combobox]')?.textContent).toContain('Preview only'));
  await waitForUI(() => expect(button('Dry-Run Sweep')?.disabled).toBe(false));
  await click(button('Dry-Run Sweep'));
  await waitForUI(() => expect(previews).toBe(1));
  expect(writes).toBe(0);
  expect(button('Execute Cleanup')?.disabled).toBe(true);
  await click(button('Save'));
  await waitForUI(() => expect(writes).toBe(1));
});

it('edits a template as a draft when a saved policy already exists', async () => {
  await renderPage('/repositories/a?tab=retention');
  await waitForUI(() => expect(container.querySelector('[role=spinbutton][aria-valuenow="5000"]')).not.toBeNull());
  const template = [...container.querySelectorAll('button')].find((el) => el.textContent?.startsWith('Clean up old Raw files'));
  await click(template);
  expect(container.querySelector('[role=spinbutton][aria-valuenow="90"]')).not.toBeNull();
  expect(container.querySelector('[role=combobox]')?.textContent).toContain('Preview only');
  expect(button('Save')?.disabled).toBe(false);
  expect(button('Dry-Run Sweep')?.disabled).toBe(false);
  expect(queryClient.getQueryData<RetentionPolicy>(['repository', 'a', 'retention'])?.maxAgeDays).toBe(5000);
});

it('pages HTML directories without loading the entire asset list and preserves URL literals as text', async () => {
  const prefix = 'build 1/中文 & #/';
  const name = '<img src=x>.html';
  const calls: URL[] = [];
  client.setConfig({ fetch: async (input) => {
    const request = input instanceof Request ? input : new Request(input);
    const url = new URL(request.url);
    if (!url.pathname.endsWith('/assets/tree')) return fixtureAPI(request);
    calls.push(url);
    const more = !url.searchParams.has('cursor');
    return Response.json({
      prefix, totalEntries: 2, hasMore: more, nextCursor: more ? 'd:%2F' : '',
      directories: more ? [{ name: '%2F', prefix: prefix + '%2F/', itemCount: 7 }] : [],
      files: more ? [] : [asset('a', prefix + name)],
    });
  } });
  await renderPage('/repositories/a?tab=html&dir=' + encodeURIComponent(prefix) + '&action=upload');
  const find = (text: string) => [...container.querySelectorAll('table a')].find((a) => a.textContent === text);
  await waitForUI(() => expect(find('%2F/')).toBeDefined());
  expect(new URL((find('%2F/') as HTMLAnchorElement).href).searchParams.get('dir')).toBe(prefix + '%2F/');
  expect(new URL((find('Parent directory') as HTMLAnchorElement).href).searchParams.get('dir')).toBe('build 1/');
  expect(detailRequests).toEqual([]);
  expect(queryClient.getQueryData(['repository', 'a', 'assets-paged', '', 0])).toBeUndefined();
  await click(button('Load more...'));
  await waitForUI(() => expect(find(name)).toBeDefined());
  expect(calls.map((url) => url.searchParams.get('cursor'))).toEqual([null, 'd:%2F']);
  expect(calls[1]?.searchParams.get('prefix')).toBe(prefix);
  expect(container.querySelector('table img')).toBeNull();
  const href = new URL((find(name) as HTMLAnchorElement).href);
  expect(href.searchParams.get('path')).toBe(prefix + name);
  expect(href.searchParams.has('action')).toBe(false);
});

it('blocks deletion if the preview has no digest', async () => {
  invalidPreview = true;
  await renderPage();
  await waitForUI(() => expect(button('Delete')).toBeDefined());
  await click(button('Delete'));
  await waitForUI(() => {
    const dialog = document.querySelector('[role="dialog"]');
    expect(dialog?.textContent).toContain('File preview is incomplete');
    expect(button('Delete', dialog ?? document)?.disabled).toBe(true);
  });
  expect(deleteRequests).toEqual([]);
});

it('does not insert an unrelated deep link into a filtered empty page', async () => {
  client.setConfig({ fetch: async (request) => {
    const req = request instanceof Request ? request : new Request(request);
    const url = new URL(req.url);
    if (url.pathname.endsWith('/assets') && url.searchParams.get('prefix') === 'missing/') {
      return Response.json({ items: [], total: 0 });
    }
    return fixtureAPI(req);
  } });
  await renderPage('/repositories/a?view=list&path=' + sharedPath);
  const row = () => container.querySelector('button[title="shared.txt"], button [title="shared.txt"]');
  await waitForUI(() => expect(row()).not.toBeNull());
  const filter = container.querySelector<HTMLInputElement>('input[placeholder="Filter by path prefix..."]')!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(filter, 'missing/');
    filter.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await waitForUI(() => expect(container.textContent).toContain('No files match the current filter.'));
  expect(row()).toBeNull();
  expect(button('Delete')).toBeDefined();
});

it('drops the reviewed plan immediately after a deletion in the mounted assets tab', async () => {
  client.setConfig({ fetch: async (request) => {
    const req = request instanceof Request ? request : new Request(request);
    if (new URL(req.url).pathname.endsWith('/retention/run')) {
      return Response.json({ dryRun: true, deletedPaths: [sharedPath], evaluatedCount: 1,
        reclaimedBytes: 2, deletedAssets: 1, planId: 'reviewed', expiresAt: new Date(Date.now() + 60000).toISOString() });
    }
    return fixtureAPI(req);
  } });
  await renderPage('/repositories/a?tab=retention&path=' + sharedPath);
  await waitForUI(() => expect(button('Dry-Run Sweep')?.disabled).toBe(false));
  await click(button('Dry-Run Sweep'));
  await waitForUI(() => expect(button('Execute Cleanup')?.disabled).toBe(false));
  await selectTab('assets');
  await waitForUI(() => expect(button('Delete')).toBeDefined());
  await click(button('Delete'));
  const dialog = () => document.querySelector('[role="dialog"]');
  await waitForUI(() => expect(button('Delete', dialog()!)?.disabled).toBe(false));
  await click(button('Delete', dialog()!));
  await waitForUI(() => expect(deleteRequests).toEqual(['a:' + sharedPath]));
  await selectTab('retention');
  await waitForUI(() => expect(button('Execute Cleanup')?.disabled).toBe(true));
  expect(container.textContent).toContain('This plan is no longer valid. Preview again.');
});

it('skips full version-ordered asset list queries when opening OCI images or group repositories', async () => {
  const ociHosted: Repository = { ...repository('oci-hosted'), name: 'docker-hosted', format: 'oci', type: 'hosted', assetCount: 33565 };
  const ociGroup: Repository = { ...repository('oci-group'), name: 'docker-group', format: 'oci', type: 'group', assetCount: 0, totalBytes: 0 };
  queryClient.setQueryData(['repository', ociHosted.id], ociHosted);
  queryClient.setQueryData(['repository', ociGroup.id], ociGroup);

  const assetListCalls: string[] = [];
  client.setConfig({ fetch: async (request) => {
    const req = request instanceof Request ? request : new Request(request);
    const url = new URL(req.url);
    if (url.pathname.endsWith('/assets') && req.method === 'GET') {
      assetListCalls.push(url.pathname + url.search);
    }
    if (url.pathname.endsWith('/_catalog')) return Response.json({ repositories: [] });
    if (url.pathname === `/api/v1/repositories/${ociHosted.id}`) return Response.json(ociHosted);
    if (url.pathname === `/api/v1/repositories/${ociGroup.id}`) return Response.json(ociGroup);
    return fixtureAPI(req);
  } });

  await renderPage(`/repositories/${ociHosted.id}`);
  await waitForUI(() => expect(container.textContent).toContain('docker-hosted'));
  await act(async () => root.unmount());
  root = createRoot(container);
  await renderPage(`/repositories/${ociGroup.id}`);
  await waitForUI(() => expect(container.textContent).toContain('docker-group'));
  expect(assetListCalls).toEqual([]);
});
