import { Suspense, lazy } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { ROUTE_LOADERS } from './App';
import { RouteFallback } from './components/ui/RouteFallback';
import { I18nProvider } from './lib/i18n';

function createMemoryStorage(initial: Record<string, string> = {}): Storage {
  const map = new Map<string, string>(Object.entries(initial));
  return {
    get length() {
      return map.size;
    },
    clear() {
      map.clear();
    },
    getItem(key: string) {
      return map.get(key) ?? null;
    },
    key(index: number) {
      return Array.from(map.keys())[index] ?? null;
    },
    removeItem(key: string) {
      map.delete(key);
    },
    setItem(key: string, value: string) {
      map.set(key, String(value));
    },
  };
}

describe('Route-level code splitting & Suspense fallback', () => {
  const originalLocalStorage = globalThis.localStorage;

  beforeEach(() => {
    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      writable: true,
      value: createMemoryStorage({ arka_locale: 'en-US' }),
    });
  });

  afterEach(() => {
    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      writable: true,
      value: originalLocalStorage,
    });
  });

  const expectedRoutes = [
    'access',
    'assetReview',
    'audits',
    'builds',
    'jobs',
    'retention',
    'recovery',
    'login',
    'migrations',
    'oidcCallback',
    'overview',
    'platform',
    'publicPortal',
    'repositories',
    'repositoryDetail',
    'directory',
    'search',
    'storagePools',
  ] as const;

  it('registers lazy dynamic loaders for every console page route', () => {
    expect(Object.keys(ROUTE_LOADERS).sort()).toEqual([...expectedRoutes].sort());
    for (const key of expectedRoutes) {
      expect(typeof ROUTE_LOADERS[key]).toBe('function');
    }
  });

  it('resolves representative lazy page modules cleanly', async () => {
    const [overview, repos, detail, migrations, platform, pools, pub, review, directory] = await Promise.all([
      ROUTE_LOADERS.overview(),
      ROUTE_LOADERS.repositories(),
      ROUTE_LOADERS.repositoryDetail(),
      ROUTE_LOADERS.migrations(),
      ROUTE_LOADERS.platform(),
      ROUTE_LOADERS.storagePools(),
      ROUTE_LOADERS.publicPortal(),
      ROUTE_LOADERS.assetReview(),
      ROUTE_LOADERS.directory(),
    ]);
    for (const mod of [overview, repos, detail, migrations, platform, pools, pub, review, directory]) {
      expect(typeof mod.default).toBe('function');
    }
  });

  it('renders Precision Vault RouteFallback in both inline and fullscreen modes with theme tokens', () => {
    const inlineHtml = renderToStaticMarkup(
      <I18nProvider>
        <RouteFallback />
      </I18nProvider>,
    );
    expect(inlineHtml).toContain('data-testid="route-fallback"');
    expect(inlineHtml).toContain('data-mode="inline"');
    expect(inlineHtml).toContain('role="status"');
    expect(inlineHtml).toContain('arka-route-bar');
    expect(inlineHtml).toContain('var(--bg-surface)');
    expect(inlineHtml).toContain('Loading...');

    globalThis.localStorage.setItem('arka_locale', 'zh-CN');
    const fullHtml = renderToStaticMarkup(
      <I18nProvider>
        <RouteFallback fullScreen />
      </I18nProvider>,
    );
    expect(fullHtml).toContain('data-testid="route-fallback"');
    expect(fullHtml).toContain('data-mode="fullscreen"');
    expect(fullHtml).toContain('var(--bg-app)');
    expect(fullHtml).toContain('加载中...');
  });

  it('renders RouteFallback when a lazy route suspends inside Suspense', () => {
    const NeverResolved = lazy(
      () => new Promise<{ default: () => null }>(() => undefined),
    );
    const html = renderToStaticMarkup(
      <I18nProvider>
        <Suspense fallback={<RouteFallback />}>
          <NeverResolved />
        </Suspense>
      </I18nProvider>,
    );
    expect(html).toContain('data-testid="route-fallback"');
    expect(html).toContain('role="status"');
  });
});
