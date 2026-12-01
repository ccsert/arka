// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Link, MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import { client } from '../client/client.gen';
import { ToastProvider } from '../components/ui/Toast';
import { I18nProvider } from '../lib/i18n';
import { PlatformPage } from './PlatformPage';

vi.mock('../lib/auth', () => ({
  useAuth: () => ({ principal: { authenticated: true, role: 'admin' } }),
}));

function AccessDestination() {
  return <output>{useLocation().search}</output>;
}

it('polls only in health and redirects legacy identity links during navigation', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.useFakeTimers();
  const config = client.getConfig();
  const calls = { ready: 0, observability: 0 };
  client.setConfig({
    baseUrl: 'https://registry.test',
    fetch: async (request) => {
      const { pathname } = new URL(request instanceof Request ? request.url : request);
      if (pathname === '/api/v1/ready') calls.ready++;
      if (pathname === '/api/v1/observability/status') calls.observability++;
      return Response.json({}, { status: 503 });
    },
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const container = document.createElement('div');
  document.body.append(container);
  const root = createRoot(container);

  const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  const tab = (id: string) => container.querySelector<HTMLElement>(`[role="tab"][id$="-trigger-${id}"]`);
  const select = async (id: string) => {
    const trigger = tab(id);
    if (!trigger) throw new Error(`Missing tab ${id}`);
    await act(async () => trigger.dispatchEvent(new MouseEvent('mousedown', { bubbles: true })));
    expect(trigger.getAttribute('aria-selected')).toBe('true');
  };

  try {
    await act(async () => root.render(
      <MemoryRouter initialEntries={['/platform?tab=gc']}>
        <I18nProvider>
          <QueryClientProvider client={queryClient}>
            <ToastProvider>
              <Link to="/platform?tab=identity">Legacy identity link</Link>
              <Routes>
                <Route path="/platform" element={<PlatformPage />} />
                <Route path="/access" element={<AccessDestination />} />
              </Routes>
            </ToastProvider>
          </QueryClientProvider>
        </I18nProvider>
      </MemoryRouter>,
    ));
    await advance(30_000);
    expect(calls).toEqual({ ready: 0, observability: 0 });

    await select('health');
    await advance(11_000);
    expect(calls.ready).toBeGreaterThanOrEqual(2);
    expect(calls.observability).toBeGreaterThanOrEqual(2);

    await select('gc');
    const previousCalls = { ...calls };
    await advance(30_000);
    expect(calls).toEqual(previousCalls);

    await act(async () => container.querySelector<HTMLAnchorElement>('a[href$="tab=identity"]')?.click());
    expect(container.querySelector('output')?.textContent).toBe('?tab=sso');
    expect(calls).toEqual(previousCalls);
  } finally {
    await act(async () => root.unmount());
    queryClient.clear();
    container.remove();
    client.setConfig(config);
    vi.useRealTimers();
    vi.unstubAllGlobals();
  }
});
