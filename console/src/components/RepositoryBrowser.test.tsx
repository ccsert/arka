// @vitest-environment happy-dom
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { client } from '../client/client.gen';
import type { Asset, AssetEvidenceStatus, AssetSignature, AssetTreeResponse, Repository, VulnerabilityScan } from '../client/types.gen';
import { I18nProvider } from '../lib/i18n';
import { ThemeProvider } from '../lib/theme';
import { RepositoryBrowser } from './RepositoryBrowser';
import { RepositorySecurityTab } from './RepositorySecurityTab';
import { ToastProvider } from './ui/Toast';

const now = '2026-01-01T00:00:00Z';
const repo: Repository = {
  id: 'repo', name: 'fixture', format: 'raw', type: 'hosted', createdAt: now, updatedAt: now,
  allowedActions: ['read'], anonymousRead: false, assetCount: 2, description: '', endpointUrl: '',
  memberIds: [], online: true, poolId: 'pool', quotaBytes: 0, quotaStatus: 'unlimited',
  quotaUsagePercent: 0, quotaWarnPercent: 0, totalBytes: 4, writePolicy: 'allow',
};
const first = asset('first.txt', 'a'.repeat(64));
const second = asset('second.txt', 'a'.repeat(64));

function asset(path: string, sha256: string): Asset {
  return {
    path, sha256, id: path, repoId: repo.id, contentType: 'text/plain', sizeBytes: 2,
    downloadCount: 0, downloadUrl: '', md5: '', sha1: '', sha512: '', origin: 'upload',
    uploader: '', uploaderIp: '', createdAt: now, updatedAt: now,
  };
}

function page(file: Asset, evidence: AssetEvidenceStatus[], nextCursor = ''): AssetTreeResponse {
  return {
    files: [file], directories: [], prefix: '', totalEntries: 2,
    evidence: { items: evidence, total: evidence.length }, hasMore: Boolean(nextCursor), nextCursor,
  };
}

const originalConfig = client.getConfig();
let container: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
let queryClient: QueryClient;

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  localStorage.setItem('arka_locale', 'en-US');
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 60_000 } } });
});

afterEach(async () => {
  await act(async () => root.unmount());
  queryClient.clear();
  container.remove();
  localStorage.clear();
  client.setConfig(originalConfig);
  vi.unstubAllGlobals();
});

function mockAPI(respond: (url: URL, method: string) => Response) {
  client.setConfig({
    baseUrl: 'https://registry.test',
    fetch: async (request) => {
      const req = request instanceof Request ? request : new Request(request);
      return respond(new URL(req.url), req.method);
    },
  });
}

const browser = <RepositoryBrowser repo={repo} totalAssetCount={2} canWrite={false} showAssetEvidence
  onDeleteAsset={() => {}} deletingAsset={false} />;

async function renderView(view: ReactNode, entry = '/?path=first.txt') {
  await act(async () => root.render(
    <MemoryRouter initialEntries={[entry]}>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <ThemeProvider><ToastProvider>{view}</ToastProvider></ThemeProvider>
        </I18nProvider>
      </QueryClientProvider>
    </MemoryRouter>,
  ));
}

async function renderTree(respond: (query: URLSearchParams) => Response) {
  mockAPI((url) => url.pathname.endsWith('/assets/tree') ? respond(url.searchParams) : Response.json({}, { status: 404 }));
  await renderView(browser);
}

function row(path: string) {
  return container.querySelector(`[title="${path}"]`)?.closest('button')?.textContent;
}

async function waitForUI(check: () => void) {
  await vi.waitFor(async () => {
    await act(async () => {});
    check();
  });
}

it('matches both path and digest on the initial page and loads evidence for additional pages', async () => {
  const signed = { path: second.path, sha256: second.sha256, scanStatus: 'completed', criticalCount: 0, highCount: 2, verifiedSignature: true } satisfies AssetEvidenceStatus;
  const old = { ...signed, path: first.path, sha256: 'b'.repeat(64) };
  const unscanned = { ...old, sha256: first.sha256, scanStatus: 'unscanned', highCount: 0, verifiedSignature: false } satisfies AssetEvidenceStatus;
  await renderTree((query) => {
    expect(query.get('includeEvidence')).toBe('true');
    return Response.json(query.has('cursor') ? page(second, [signed]) : page(first, [unscanned, signed, old], 'f:first.txt'));
  });
  await waitForUI(() => expect(row(first.path)).toContain('Unscanned'));
  expect(row(first.path)).not.toMatch(/Trusted signature|High-risk/);
  const loadMore = [...container.querySelectorAll('button')].find((button) => button.textContent.includes('Load more'));
  expect(loadMore).toBeDefined();
  await act(async () => loadMore?.click());
  await waitForUI(() => expect(row(second.path)).toContain('Trusted signature verified'));
  expect(row(second.path)).toContain('High-risk vulnerabilities');
});

it('shows the server evidence failure without making a second page request', async () => {
  const attempts: (string | null)[] = [];
  await renderTree((query) => {
    const includeEvidence = query.get('includeEvidence');
    attempts.push(includeEvidence);
    return Response.json({ ...page(first, []), evidence: undefined, evidenceUnavailable: true });
  });
  await waitForUI(() => expect(row(first.path)).toContain('Evidence lookup failed'));
  expect(row(first.path)).not.toContain('Unscanned');
  expect(attempts).toEqual(['true']);
});

it('loads all 201 files in the detail pane for a selected version and preserves the first page when the second fails', async () => {
  const artifactId = 'artifact';
  const files = Array.from({ length: 201 }, (_, index) => asset(`file-${index + 1}.txt`, first.sha256));
  const offsets: number[] = [];
  mockAPI((url) => {
    if (url.pathname.endsWith('/artifacts')) {
      return Response.json({ items: [{ id: artifactId, repoId: repo.id, namespace: '', name: 'Package fixture', version: '1.0' }], total: 1 });
    }
    if (url.pathname.endsWith('/assets') && url.searchParams.get('artifactId') === artifactId) {
      const offset = Number(url.searchParams.get('offset'));
      expect(url.searchParams.get('limit')).toBe('200');
      offsets.push(offset);
      if (offset > 0 && offsets.length === 2) {
        return Response.json({ detail: 'Temporary failure' }, { status: 500 });
      }
      return Response.json({ items: files.slice(offset, offset + 200), total: files.length });
    }
    return Response.json({}, { status: 404 });
  });
  await renderView(<RepositoryBrowser {...browser.props} repo={{...repo, format: 'npm'}} />);
  await click(control(container, 'button', 'Packages'));

  const artifact = () => container.querySelector<HTMLButtonElement>('button[aria-controls][aria-expanded]');
  await waitForUI(() => expect(artifact()?.getAttribute('aria-expanded')).toBe('false'));
  expect(offsets).toEqual([]);
  await click(artifact() ?? undefined);
  expect(artifact()?.getAttribute('aria-expanded')).toBe('true');
  await waitForUI(() => expect(control(container, 'button', '1.0')).toBeDefined());
  await click(control(container, 'button', '1.0'));
  await waitForUI(() => expect(container.textContent).toContain('200 / 201 files loaded'));
  expect(row('file-200.txt')).toBeDefined();
  expect(container.querySelector('[aria-label="Version files"]')?.textContent).toContain('file-200.txt');
  expect(row('file-201.txt')).toBeUndefined();

  await click(control(container, 'button', 'Load more...'));
  await waitForUI(() => expect(container.querySelector('[role="alert"]')?.textContent).toContain('Temporary failure'));
  expect(row('file-1.txt')).toBeDefined();
  expect(container.textContent).toContain('200 / 201 files loaded');

  await click(control(container, 'button', 'Retry'));
  await waitForUI(() => expect(container.textContent).toContain('201 / 201 files loaded'));
  expect(row('file-201.txt')).toBeDefined();
  expect(control(container, 'button', 'Load more...')).toBeUndefined();
  expect(offsets).toEqual([0, 200, 200]);

  await click(artifact() ?? undefined);
  expect(artifact()?.getAttribute('aria-expanded')).toBe('false');
  expect(container.querySelector('[aria-label="Version files"]')?.textContent).toContain('file-201.txt');
});

function control<T extends HTMLElement>(scope: ParentNode, selector: string, label: string) {
  return [...scope.querySelectorAll<T>(selector)].find((element) => element.textContent?.trim() === label);
}

async function click(button: HTMLElement | undefined) {
  if (!button) throw new Error('Missing button');
  await act(async () => button.click());
}

async function fill(field: HTMLInputElement | HTMLTextAreaElement | null, value: string) {
  if (!field) throw new Error('Missing form field');
  const prototype = field instanceof HTMLInputElement ? HTMLInputElement.prototype : HTMLTextAreaElement.prototype;
  await act(async () => {
    Object.getOwnPropertyDescriptor(prototype, 'value')?.set?.call(field, value);
    field.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

async function openSignaturesTab(count: number) {
  const signaturesTab = () => control<HTMLElement>(container, '[role="tab"]', `Signatures (${count})`);
  await waitForUI(() => expect(signaturesTab()).toBeDefined());
  await act(async () => signaturesTab()?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true })));
}

async function submitEvidenceForm(action: string, signatureValue?: string) {
  await click(control(container, 'button', action));
  const dialog = document.querySelector('[role="dialog"]');
  if (!dialog) throw new Error(`Missing ${action} dialog`);
  await click(control(dialog, '[role="combobox"]', 'Select an asset from this repository...'));
  await click(document.querySelector<HTMLElement>('[role="listbox"] [role="option"]') ?? undefined);
  if (signatureValue) await fill(dialog.querySelector('textarea[required]'), signatureValue);
  const submit = control<HTMLButtonElement>(dialog, 'button[type="submit"]', action);
  expect(submit?.disabled).toBe(false);
  await click(submit);
}

const signature: AssetSignature = {
  id: 'signature', assetPath: first.path, sha256: first.sha256, repoId: repo.id, scheme: 'cosign',
  createdAt: now, createdBy: '', keyId: '', publicKeyPem: '', payload: {}, signature: 'c2ln', verified: true, verifyError: '',
};
const scan: VulnerabilityScan = {
  id: 'scan', assetPath: first.path, sha256: first.sha256, repoId: repo.id, scanner: 'builtin',
  createdAt: now, updatedAt: now, status: 'pending', policyRevision: 0, reused: false,
  criticalCount: 0, highCount: 0, mediumCount: 0, lowCount: 0, unknownCount: 0, findings: [], errorMessage: '',
};
const unscanned = { scanStatus: 'unscanned', verifiedSignature: false } as const;
const signed = { ...unscanned, verifiedSignature: true } as const;
type EvidenceBadgeState = Pick<AssetEvidenceStatus, 'scanStatus' | 'verifiedSignature'>;

function expectAssetBadges(expected: EvidenceBadgeState) {
  const text = row(first.path);
  expect(text).toContain(expected.scanStatus === 'pending' ? 'Pending' : 'Unscanned');
  if (expected.verifiedSignature) {
    expect(text).toContain('Trusted signature verified');
  } else {
    expect(text).not.toContain('Trusted signature verified');
  }
}

it.each([
  {
    action: 'deleting a signature',
    method: 'DELETE',
    endpoint: '/signatures/signature',
    before: signed,
    after: unscanned,
    response: () => new Response(null, { status: 204 }),
    submit: async () => {
      await openSignaturesTab(1);
      await click(container.querySelector<HTMLButtonElement>('button[aria-label="Delete"]') ?? undefined);
      await click(control(document, '[role="dialog"] button', 'Delete'));
    },
  },
  {
    action: 'triggering a scan',
    method: 'POST',
    endpoint: '/scans',
    before: unscanned,
    after: { ...unscanned, scanStatus: 'pending' } as const,
    response: () => Response.json(scan, { status: 202 }),
    submit: () => submitEvidenceForm('Scan Now'),
  },
  {
    action: 'attaching a signature',
    method: 'POST',
    endpoint: '/signatures',
    before: unscanned,
    after: signed,
    response: () => Response.json(signature, { status: 201 }),
    submit: async () => {
      await openSignaturesTab(0);
      await submitEvidenceForm('Attach & Verify', signature.signature);
    },
  },
])('refreshes fresh tree and filtered evidence after $action', async (scenario) => {
  let evidence: EvidenceBadgeState = scenario.before;
  let treeReads = 0;
  let filteredReads = 0;
  let mutations = 0;
  const evidenceItems = () => [{
    path: first.path, sha256: first.sha256, criticalCount: 0, highCount: 0, ...evidence,
  } satisfies AssetEvidenceStatus];
  mockAPI((url, method) => {
    if (method === scenario.method && url.pathname.endsWith(scenario.endpoint)) {
      mutations++;
      evidence = scenario.after;
      return scenario.response();
    }
    if (url.pathname.endsWith('/assets/tree')) {
      treeReads++;
      return Response.json(page(first, evidenceItems()));
    }
    if (url.pathname.endsWith('/assets') && url.searchParams.get('includeEvidence') === 'true') {
      filteredReads++;
      return Response.json({ items: [first], total: 1, evidence: { items: evidenceItems(), total: 1 } });
    }
    if (url.pathname.endsWith('/signatures')) {
      const items = evidence.verifiedSignature ? [signature] : [];
      return Response.json({ items, total: items.length });
    }
    if (url.pathname.endsWith('/scans')) {
      const items = evidence.scanStatus === 'pending' ? [scan] : [];
      return Response.json({ items, total: items.length });
    }
    return Response.json({}, { status: 404 });
  });

  const filter = () => fill(container.querySelector('input[placeholder="Filter by path prefix..."]'), 'first');
  const treeKey = ['repository', repo.id, 'tree', '', 0, true];
  const filteredKey = ['repository', repo.id, 'assets-paged-evidence', 'first', 0];
  await renderView(browser);
  await waitForUI(() => {
    expect(treeReads).toBe(1);
    expectAssetBadges(scenario.before);
  });
  await filter();
  await waitForUI(() => {
    expect(filteredReads).toBe(1);
    expectAssetBadges(scenario.before);
  });

  await renderView(<RepositorySecurityTab repoId={repo.id} repoType="hosted" canAdmin canAttachEvidence assets={[first]} />);
  expect(queryClient.getQueryState(treeKey)?.isInvalidated).toBe(false);
  expect(queryClient.getQueryState(filteredKey)?.isInvalidated).toBe(false);
  await scenario.submit();
  await waitForUI(() => {
    expect(mutations).toBe(1);
    expect(queryClient.getQueryState(treeKey)?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(filteredKey)?.isInvalidated).toBe(true);
  });

  await renderView(browser);
  await waitForUI(() => {
    expect(treeReads).toBe(2);
    expectAssetBadges(scenario.after);
  });
  await filter();
  await waitForUI(() => {
    expect(filteredReads).toBe(2);
    expectAssetBadges(scenario.after);
  });
});

it('keeps OCI directory queries inside published tags until internal objects are explicitly requested', async () => {
  const prefixes: string[] = [];
  mockAPI((url) => {
    if (url.pathname.endsWith('/assets/tree')) {
      prefixes.push(url.searchParams.get('prefix') ?? '');
      return Response.json({ files: [], directories: [], totalEntries: 0, hasMore: false });
    }
    if (url.pathname.endsWith('/_catalog')) return Response.json({ repositories: [] });
    return Response.json({ items: [], total: 0 });
  });
  await renderView(<RepositoryBrowser repo={{ ...repo, format: 'oci' }} totalAssetCount={2} canWrite={false}
    showAssetEvidence={false} onDeleteAsset={() => {}} deletingAsset={false} />, '/');
  function findButton(label: string) {
    const button = [...container.querySelectorAll('button')].find((x) => x.textContent?.trim() === label);
    expect(button, label).toBeDefined();
    return button!;
  }
  await act(async () => findButton('Tree').click());
  await waitForUI(() => expect(prefixes).toEqual(['manifests/tags/']));
  await act(async () => findButton('Show internal objects').click());
  await waitForUI(() => expect(prefixes).toEqual(['manifests/tags/', '']));
});

it('highlights a deep linked version and locates its file in the right pane even off the first pages', async () => {
  const chosen = { ...asset('@pipeone/api-client/-/api-client-2.14.0.tgz', first.sha256), id: 'chosen-file' };
  const located = { id: 'chosen-version', repoId: repo.id, namespace: '@pipeone', name: 'api-client', version: '2.14.0', createdAt: now, updatedAt: now };
  const top = { ...located, id: 'other-component', name: 'cli', version: '2.99.0' };
  const exact: string[] = [];
  mockAPI((url) => {
    if (url.pathname.endsWith('/assets/detail')) return Response.json({
      asset: chosen, artifact: located, siblingAssets: [], usageSnippets: [], downloadPath: '/repository/npm/a',
      security: { sbomCount: 0, verifiedSignatures: 0, latestScanStatus: '', criticalCount: 0, highCount: 0, mediumCount: 0, lowCount: 0, quarantined: false, quarantineReason: '' },
      filename: 'api-client-2.14.0.tgz', format: 'npm', repoName: 'npm-hosted', repoType: 'hosted',
    });
    if (url.pathname.endsWith('/artifacts')) {
      if (url.searchParams.get('groupBy') === 'component') return Response.json({ items: [top], total: 100 });
      exact.push((url.searchParams.get('componentNamespace') ?? '') + '/' + url.searchParams.get('componentName'));
      return Response.json({ items: [{ ...located, id: 'other-version', version: '2.15.0' }], total: 51 });
    }
    if (url.pathname.endsWith('/assets')) return Response.json({ items: [first], total: 201 });
    return Response.json({}, { status: 404 });
  });
  await renderView(<RepositoryBrowser repo={{ ...repo, format: 'npm' }} totalAssetCount={205}
    canWrite={false} showAssetEvidence={false} onDeleteAsset={() => {}} deletingAsset={false} />,
  '/?view=packages&path=' + encodeURIComponent(chosen.path));
  await waitForUI(() => {
    const parent = container.querySelector('button[aria-label="@pipeone/api-client"]');
    expect(parent?.getAttribute('aria-expanded')).toBe('true');
    expect(parent?.hasAttribute('aria-current')).toBe(false);
    const group = document.getElementById(parent!.getAttribute('aria-controls')!);
    expect(group?.querySelectorAll('[aria-current=true]')).toHaveLength(1);
    expect(group?.querySelector('[aria-current=true]')?.textContent).toContain('2.14.0');
    expect(container.querySelector('[aria-label="Version files"] [aria-current=true]')?.textContent).toContain('api-client-2.14.0.tgz');
    expect(exact).toEqual(['@pipeone/api-client']);
  });
  expect([...container.querySelectorAll('button')].filter((b) => b.textContent?.trim().startsWith('@pipeone/api-client'))).toHaveLength(1);
});

it('uses the visible compact directory for deletion preview and never deletes before confirmation', async () => {
  const calls: [string, string][] = [];
  mockAPI((url, method) => {
    calls.push([method, url.pathname]);
    if (url.pathname.endsWith('/assets/tree')) return Response.json({
      ...page(first, []), directories: [{ name: 'org', prefix: 'org/', compactPrefix: 'org/example/app/', itemCount: 2 }],
    });
    if (method === 'POST') return Response.json({
      prefix: 'org/example/app/', matchedCount: 2, totalBytes: 4, deniedCount: 0,
      allowed: true, samplePaths: ['org/example/app/one.txt', 'org/example/app/two.txt'],
    });
    return Response.json({}, { status: 404 });
  });
  await renderView(<RepositoryBrowser repo={repo} totalAssetCount={2} canWrite canDirectoryDelete
    showAssetEvidence={false} onDeleteAsset={() => {}} deletingAsset={false} />);
  const remove = () => container.querySelector<HTMLButtonElement>('button[aria-label="Delete directory org/example/app/"]');
  await waitForUI(() => expect(remove()).not.toBeNull());
  expect(container.textContent).toContain('org/example/app');
  await click(remove() ?? undefined);
  await waitForUI(() => expect(document.querySelector('[role=dialog]')?.textContent).toContain('org/example/app/two.txt'));
  const confirm = control<HTMLButtonElement>(document, 'button', 'Permanently Delete Directory');
  expect(confirm?.disabled).toBe(true);
  expect(calls.filter(([method]) => method !== 'GET').map(([method]) => method)).toEqual(['POST']);
});

it('renders OCI group repositories cleanly in Images view without dead Tree/List toggles and queries properties via group ID', async () => {
  const groupRepo: Repository = { ...repo, id: 'docker-group-id', name: 'docker-group', format: 'oci', type: 'group', assetCount: 0, totalBytes: 0 };
  const calls: string[] = [];
  mockAPI((url) => {
    calls.push(url.pathname + url.search);
    if (url.pathname === '/v2/docker-group/_catalog') return Response.json({ repositories: ['aerok-ai'] });
    if (url.pathname === '/v2/docker-group/aerok-ai/tags/list') return Response.json({ name: 'aerok-ai', tags: ['latest'] });
    if (url.pathname === '/v2/docker-group/aerok-ai/manifests/latest') {
      return new Response(JSON.stringify({ schemaVersion: 2, layers: [{ digest: 'sha256:' + 'b'.repeat(64), size: 128 }] }), {
        headers: { 'Content-Type': 'application/vnd.oci.image.manifest.v1+json', 'Docker-Content-Digest': 'sha256:' + 'a'.repeat(64) },
      });
    }
    if (url.pathname === '/api/v1/repositories/docker-group-id/assets/detail') {
      return Response.json({
        asset: { ...asset('manifests/tags/aerok-ai/latest', 'a'.repeat(64)), id: 'asset-1', repoId: 'docker-hosted-id' },
        artifact: { id: 'art-1', repoId: 'docker-hosted-id', namespace: 'aerok-ai', name: 'aerok-ai', version: 'latest', createdAt: now, updatedAt: now },
        filename: 'latest', repoName: 'docker-group', format: 'oci', repoType: 'group',
        downloadPath: '/v2/docker-group/aerok-ai/manifests/latest', siblingAssets: [],
        usageSnippets: [{ title: 'docker pull', language: 'bash', description: 'Pull image', content: 'docker pull registry.test/docker-group/aerok-ai:latest' }],
        security: { criticalCount: 0, highCount: 0, lowCount: 0, mediumCount: 0, latestScanStatus: 'unscanned', quarantineReason: '', quarantined: false, sbomCount: 0, verifiedSignatures: 0 },
      });
    }
    if (url.pathname === '/api/v1/repositories/docker-group-id/assets/asset-1/properties') {
      return Response.json({ items: [{ key: 'env', value: 'prod' }], total: 1 });
    }
    if (url.pathname === '/api/v1/assets/asset-1/sbom') {
      return Response.json({ items: [], total: 0, assetId: 'asset-1', repoId: 'docker-group-id', sha256: 'a'.repeat(64), policyRevision: 1 });
    }
    return Response.json({}, { status: 404 });
  });

  await renderView(
    <RepositoryBrowser repo={groupRepo} totalAssetCount={0} canWrite={false} showAssetEvidence={false} onDeleteAsset={() => {}} deletingAsset={false} />,
    '/?path=' + encodeURIComponent('manifests/tags/aerok-ai/latest'),
  );

  await waitForUI(() => {
    expect(container.textContent).toContain('docker pull registry.test/docker-group/aerok-ai:latest');
    expect(container.textContent).toContain('env');
    expect(container.textContent).toContain('prod');
  });
  // Dead Tree and List controls must not appear on OCI group repos.
  expect(control(container, 'button', 'Tree')).toBeUndefined();
  expect(control(container, 'button', 'List')).toBeUndefined();
  // Never queries direct /assets list for group repos, and uses group repo ID for properties.
  expect(calls.some((c) => c.startsWith('/api/v1/repositories/docker-group-id/assets?'))).toBe(false);
  expect(calls).toContain('/api/v1/repositories/docker-group-id/assets/asset-1/properties');
});
