// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Link, MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { client } from '../client/client.gen';
import type { Repository } from '../client/types.gen';
import { ToastProvider } from '../components/ui/Toast';
import { setStoredToken } from '../lib/api';
import { AuthProvider } from '../lib/auth';
import { I18nProvider } from '../lib/i18n';
import { ThemeProvider } from '../lib/theme';
import { RepositoriesPage } from './RepositoriesPage';

function repository(name: string): Repository {
  return {
    id: name, name, format: 'raw', type: 'hosted', createdAt: '', updatedAt: '',
    allowedActions: ['read'], anonymousRead: true, assetCount: 1, description: '',
    endpointUrl: '', memberIds: [], online: true, poolId: 'pool', quotaBytes: 0,
    quotaStatus: 'unlimited', quotaUsagePercent: 0, quotaWarnPercent: 0,
    totalBytes: 4, writePolicy: 'allow',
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
  localStorage.removeItem('arka_locale');
  setStoredToken(null);
  client.setConfig(originalConfig);
  vi.unstubAllGlobals();
});

async function renderDirectory(respond: (query: URLSearchParams) => Response,
  mutate?: (name: string, body: unknown) => Response, role?: 'admin' | 'member') {
  if (role) setStoredToken('test-token');
  client.setConfig({
    baseUrl: 'https://registry.test',
    fetch: async (request) => {
      const incoming = request instanceof Request ? request : new Request(request);
      const url = new URL(incoming.url);
      if (role && url.pathname === '/api/v1/auth/me') return Response.json({
        userId: 'test-user', username: 'test-user', authenticated: true, role,
      });
      if (incoming.method === 'PATCH' && mutate) return mutate(url.pathname.split('/').at(-1) ?? '', await incoming.json());
      if (url.pathname === '/api/v1/formats') return Response.json({ items: [], total: 0 });
      if (url.pathname === '/api/v1/repositories') return respond(url.searchParams);
      return Response.json({}, { status: 404 });
    },
  });
  await act(async () => root.render(
    <MemoryRouter initialEntries={['/repositories?format=raw']}>
      <QueryClientProvider client={queryClient}>
        <AuthProvider>
          <I18nProvider>
            <ThemeProvider>
              <ToastProvider>
                <Link to="/repositories?format=npm">Switch URL format</Link>
                <RepositoriesPage />
              </ToastProvider>
            </ThemeProvider>
          </I18nProvider>
        </AuthProvider>
      </QueryClientProvider>
    </MemoryRouter>,
  ));
}

function waitForUI(check: () => void) {
  return vi.waitFor(async () => {
    await act(async () => { await new Promise((resolve) => window.setTimeout(resolve, 10)); });
    check();
  });
}

function waitForRepo(name: string) {
  return waitForUI(() => expect(container.querySelector(`a[title="${name}"]`)).not.toBeNull());
}

async function click(label: string) {
  const control = [...document.body.querySelectorAll<HTMLElement>('a,button')].find((element) => element.textContent?.trim() === label || element.getAttribute('aria-label') === label);
  if (!control) throw new Error(`Cannot find ${label}`);
  await act(async () => control.click());
}

it('starts a new search, URL format and type filter at offset zero', async () => {
  const requests: URLSearchParams[] = [];
  await renderDirectory((query) => {
    requests.push(query);
    const name = [query.get('format'), query.get('q') ?? 'none', query.get('type') ?? 'all', query.get('offset')].join('-');
    return Response.json({ items: [repository(name)], total: 51 });
  });
  await waitForRepo('raw-none-all-0');
  await click('Next');
  await waitForRepo('raw-none-all-50');

  const search = container.querySelector<HTMLInputElement>('input[placeholder^="Search "]');
  expect(search?.maxLength).toBe(256);
  if (!search) throw new Error('Missing repository search');
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(search, 'needle');
    search.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await act(async () => { await new Promise((resolve) => window.setTimeout(resolve, 260)); });
  await waitForRepo('raw-needle-all-0');
  await click('Next');
  await waitForRepo('raw-needle-all-50');

  await click('Switch URL format');
  await waitForRepo('npm-needle-all-0');
  await click('Hosted');
  await waitForRepo('npm-needle-hosted-0');

  expect(requests.map((q) => [q.get('limit'), q.get('offset'), q.get('format'), q.get('type'), q.get('q')])).toEqual([
    ['50', '0', 'raw', null, null],
    ['50', '50', 'raw', null, null],
    ['50', '0', 'raw', null, 'needle'],
    ['50', '50', 'raw', null, 'needle'],
    ['50', '0', 'npm', null, 'needle'],
    ['50', '0', 'npm', 'hosted', 'needle'],
  ]);
});

it('retries a failed directory request and shows the filtered empty state', async () => {
  const requests: URLSearchParams[] = [];
  await renderDirectory((query) => {
    requests.push(query);
    if (requests.length === 1) {
      return Response.json({ status: 500, title: 'Directory failed', detail: 'Directory failed' }, { status: 500 });
    }
    return Response.json({ items: [], total: 0 });
  });

  await waitForUI(() => expect(container.textContent).toContain('Directory failed'));
  await click('Retry');
  await waitForUI(() => expect(container.textContent).toContain('No matching repositories.'));
  expect(container.textContent).toContain('Clear filters');
  expect(requests.map((q) => [q.get('offset'), q.get('format')])).toEqual([['0', 'raw'], ['0', 'raw']]);
});

it('confirms only selected changes, reports failures, and retries only failed repositories', async () => {
  const rows = [
    { ...repository('alpha'), anonymousRead: false },
    { ...repository('beta'), anonymousRead: false, type: 'group' as const, memberIds: ['alpha'] },
    repository('already-public'),
    { ...repository('unselected-private'), anonymousRead: false },
  ];
  const writes: [string, unknown][] = [];
  let failBeta = true;
  await renderDirectory(() => Response.json({ items: rows, total: 4 }), (name, body) => {
    writes.push([name, body]);
    if (name === 'beta' && failBeta) {
      failBeta = false;
      return Response.json({ detail: 'Concurrent configuration update' }, { status: 409 });
    }
    const row = rows.find((repo) => repo.name === name);
    if (!row) return Response.json({}, { status: 404 });
    row.anonymousRead = true;
    return Response.json(row);
  }, 'admin');
  await waitForRepo('alpha');
  await click('Select repository alpha');
  await click('Select repository beta');
  await click('Select repository already-public');
  expect(container.querySelector('[aria-label="Select repositories on this page"]')?.getAttribute('aria-checked')).toBe('mixed');
  await click('Enable anonymous read');
  expect(writes).toEqual([]);
  const dialog = document.querySelector('[role=dialog]');
  expect(dialog?.textContent).toContain('beta');
  expect(dialog?.textContent).not.toContain('already-public');
  expect(dialog?.textContent).not.toContain('unselected-private');
  await click('Apply to 2 repositories');
  await waitForUI(() => expect(document.querySelector('[role=dialog]')?.textContent).toContain('Concurrent configuration update'));
  await click('Retry unconfirmed updates');
  await waitForUI(() => expect(document.querySelector('[role=dialog]')).toBeNull());
  expect(writes).toEqual([['alpha', { anonymousRead: true }], ['beta', { anonymousRead: true }], ['beta', { anonymousRead: true }]]);
  expect(rows[1]?.memberIds).toEqual(['alpha']);
});

it('does not show batch settings to non-admin users', async () => {
  await renderDirectory(() => Response.json({ items: [repository('raw')], total: 1 }), undefined, 'member');
  await waitForRepo('raw');
  expect(container.querySelector('[role=checkbox]')).toBeNull();
});
