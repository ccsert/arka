// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import { client } from '../client/client.gen';
import type { Repository } from '../client/types.gen';
import { ToastProvider } from '../components/ui/Toast';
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

it('requests directory pages and resets the offset when a server filter changes', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  localStorage.setItem('arka_locale', 'en-US');
  const container = document.createElement('div');
  document.body.append(container);
  const root = createRoot(container);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const originalConfig = client.getConfig();
  const requests: URLSearchParams[] = [];
  client.setConfig({
    baseUrl: 'https://registry.test',
    fetch: async (request) => {
      const url = new URL((request instanceof Request ? request : new Request(request)).url);
      if (url.pathname === '/api/v1/formats') return Response.json({ items: [], total: 0 });
      if (url.pathname !== '/api/v1/repositories') return Response.json({}, { status: 404 });
      const query = url.searchParams;
      requests.push(query);
      if (query.get('type') === 'hosted') return Response.json({ items: [repository('filtered-hosted')], total: 1 });
      const name = query.get('offset') === '50' ? 'second-page-repo' : 'first-page-repo';
      return Response.json({ items: [repository(name)], total: 51 });
    },
  });
  const waitForText = (value: string) => vi.waitFor(async () => {
    await act(async () => {});
    expect(container.querySelector(`a[title="${value}"]`)).not.toBeNull();
  });
  const click = async (label: string) => {
    const button = [...container.querySelectorAll('button')].find((element) => element.textContent?.trim() === label);
    if (!button) throw new Error(`Cannot find ${label}`);
    await act(async () => button.click());
  };

  try {
    await act(async () => root.render(
      <MemoryRouter initialEntries={['/repositories?format=raw']}>
        <QueryClientProvider client={queryClient}>
          <AuthProvider>
            <I18nProvider>
              <ThemeProvider>
                <ToastProvider><RepositoriesPage /></ToastProvider>
              </ThemeProvider>
            </I18nProvider>
          </AuthProvider>
        </QueryClientProvider>
      </MemoryRouter>,
    ));
    await waitForText('first-page-repo');
    await click('Next');
    await waitForText('second-page-repo');
    await click('Hosted');
    await waitForText('filtered-hosted');
    expect(requests.map((q) => [q.get('limit'), q.get('offset'), q.get('format'), q.get('type')])).toEqual([
      ['50', '0', 'raw', null],
      ['50', '50', 'raw', null],
      ['50', '0', 'raw', 'hosted'],
    ]);
  } finally {
    await act(async () => root.unmount());
    queryClient.clear();
    container.remove();
    localStorage.removeItem('arka_locale');
    client.setConfig(originalConfig);
    vi.unstubAllGlobals();
  }
});
