// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { client } from '../client/client.gen';
import type { Asset, AssetEvidenceStatus, AssetTreeResponse, Repository } from '../client/types.gen';
import { I18nProvider } from '../lib/i18n';
import { RepositoryBrowser } from './RepositoryBrowser';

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
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
});

afterEach(async () => {
  await act(async () => root.unmount());
  queryClient.clear();
  container.remove();
  localStorage.clear();
  client.setConfig(originalConfig);
  vi.unstubAllGlobals();
});

async function renderTree(respond: (query: URLSearchParams) => Response) {
  client.setConfig({
    baseUrl: 'https://registry.test',
    fetch: async (request) => {
      const url = new URL(request instanceof Request ? request.url : request);
      return url.pathname.endsWith('/assets/tree') ? respond(url.searchParams) : Response.json({}, { status: 404 });
    },
  });
  await act(async () => root.render(
    <MemoryRouter initialEntries={['/?path=first.txt']}>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <RepositoryBrowser repo={repo} totalAssetCount={2} canWrite={false} showAssetEvidence
            onDeleteAsset={() => {}} deletingAsset={false} />
        </I18nProvider>
      </QueryClientProvider>
    </MemoryRouter>,
  ));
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

it('keeps the asset page visible and reports an evidence lookup failure', async () => {
  const attempts: (string | null)[] = [];
  await renderTree((query) => {
    const includeEvidence = query.get('includeEvidence');
    attempts.push(includeEvidence);
    return includeEvidence
      ? Response.json({ detail: 'evidence storage unavailable' }, { status: 500 })
      : Response.json({ ...page(first, []), evidence: undefined });
  });
  await waitForUI(() => expect(row(first.path)).toContain('Evidence lookup failed'));
  expect(row(first.path)).not.toContain('Unscanned');
  expect(attempts).toEqual(['true', null]);
});
