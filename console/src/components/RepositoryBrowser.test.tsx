// @vitest-environment happy-dom
import { act, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { client } from '../client/client.gen';
import type { Asset, AssetEvidenceStatus, AssetSignature, AssetTreeResponse, Repository } from '../client/types.gen';
import { I18nProvider } from '../lib/i18n';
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

async function renderView(view: ReactNode) {
  await act(async () => root.render(
    <MemoryRouter initialEntries={['/?path=first.txt']}>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <ToastProvider>{view}</ToastProvider>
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

it('refreshes fresh tree and filtered evidence after deleting a signature on the security tab', async () => {
  const signature: AssetSignature = {
    id: 'signature', assetPath: first.path, sha256: first.sha256, repoId: repo.id, scheme: 'cosign',
    createdAt: now, createdBy: '', keyId: '', publicKeyPem: '', payload: {}, signature: '', verified: true, verifyError: '',
  };
  let signed = true;
  let filteredReads = 0;
  const requestsForEvidence = () => [{
    path: first.path, sha256: first.sha256, scanStatus: 'unscanned',
    criticalCount: 0, highCount: 0, verifiedSignature: signed,
  } satisfies AssetEvidenceStatus];
  mockAPI((url, method) => {
    if (url.pathname.endsWith('/assets/tree')) return Response.json(page(first, requestsForEvidence()));
    if (url.pathname.endsWith('/assets') && url.searchParams.get('includeEvidence') === 'true') {
      filteredReads++;
      return Response.json({ items: [first], total: 1, evidence: { items: requestsForEvidence(), total: 1 } });
    }
    if (url.pathname.endsWith('/signatures')) return Response.json({ items: signed ? [signature] : [], total: Number(signed) });
    if (url.pathname.endsWith('/signatures/signature') && method === 'DELETE') {
      signed = false;
      return new Response(null, { status: 204 });
    }
    return Response.json({}, { status: 404 });
  });

  const filter = async () => {
    const input = container.querySelector<HTMLInputElement>('input[placeholder="Filter by path prefix..."]');
    if (!input) throw new Error('Missing asset filter');
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, 'first');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
  };
  const click = async (button: HTMLElement | undefined | null) => {
    if (!button) throw new Error('Missing security action');
    await act(async () => button.click());
  };
  const treeKey = ['repository', repo.id, 'tree', '', 0, true];
  const filteredKey = ['repository', repo.id, 'assets-paged-evidence', 'first', 0];
  await renderView(browser);
  await waitForUI(() => expect(row(first.path)).toContain('Trusted signature verified'));
  await filter();
  await waitForUI(() => {
    expect(filteredReads).toBe(1);
    expect(row(first.path)).toContain('Trusted signature verified');
  });

  await renderView(<RepositorySecurityTab repoId={repo.id} repoType="hosted" canAdmin={false}
    canAttachEvidence canReadScans={false} assets={[first]} />);
  const signaturesTab = () => [...container.querySelectorAll<HTMLElement>('[role="tab"]')]
    .find((tab) => tab.textContent === 'Signatures (1)');
  await waitForUI(() => expect(signaturesTab()).toBeDefined());
  await act(async () => signaturesTab()?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true })));
  await click(container.querySelector<HTMLButtonElement>('button[aria-label="Delete"]'));
  const dialog = document.querySelector('[role="dialog"]');
  await click([...dialog?.querySelectorAll('button') ?? []].find((button) => button.textContent === 'Delete'));
  await waitForUI(() => {
    expect(queryClient.getQueryState(treeKey)?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(filteredKey)?.isInvalidated).toBe(true);
  });

  await renderView(browser);
  await waitForUI(() => {
    expect(row(first.path)).toContain('Unscanned');
    expect(row(first.path)).not.toContain('Trusted signature verified');
  });
  await filter();
  await waitForUI(() => {
    expect(filteredReads).toBe(2);
    expect(row(first.path)).not.toContain('Trusted signature verified');
    expect(row(first.path)).toContain('Unscanned');
  });
});
