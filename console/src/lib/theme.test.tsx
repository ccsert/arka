import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  THEME_REVEAL_DURATION_MS,
  THEME_REVEAL_EASING,
  THEME_STORAGE_KEY,
  ThemeProvider,
  computeRevealRadius,
  createThemeTransitionController,
  persistAndApplyTheme,
  resolveTransitionOrigin,
  useTheme,
  type ThemeMode,
  type ResolvedTheme,
  type ViewTransitionHandle,
} from './theme';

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

interface FakeRoot {
  attributes: Map<string, string>;
  classes: Set<string>;
  setAttribute: (name: string, value: string) => void;
  getAttribute: (name: string) => string | null;
  removeAttribute: (name: string) => void;
  classList: {
    toggle: (token: string, force?: boolean) => boolean;
    contains: (token: string) => boolean;
  };
  animate: ReturnType<typeof vi.fn>;
}

function createFakeRoot(): FakeRoot {
  const attributes = new Map<string, string>();
  const classes = new Set<string>();

  return {
    attributes,
    classes,
    setAttribute(name: string, value: string) {
      attributes.set(name, value);
    },
    getAttribute(name: string) {
      return attributes.get(name) ?? null;
    },
    removeAttribute(name: string) {
      attributes.delete(name);
    },
    classList: {
      toggle(token: string, force?: boolean) {
        const shouldAdd = force === undefined ? !classes.has(token) : force;
        if (shouldAdd) {
          classes.add(token);
        } else {
          classes.delete(token);
        }
        return shouldAdd;
      },
      contains(token: string) {
        return classes.has(token);
      },
    },
    animate: vi.fn(() => ({ cancel: vi.fn() })),
  };
}

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (reason?: unknown) => void;
}

function createDeferred<T = void>(): Deferred<T> {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function flushMicrotasks(): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, 0));
}

describe('theme radial curtain reveal', () => {
  const originalWindow = globalThis.window;
  const originalDocument = globalThis.document;
  const originalLocalStorage = globalThis.localStorage;

  let root: FakeRoot;
  let reducedMotion = false;
  let prefersDark = false;
  let startViewTransitionMock: ReturnType<typeof vi.fn> | undefined;

  function installBrowserEnv(options?: {
    withViewTransition?: boolean;
    reducedMotion?: boolean;
    prefersDark?: boolean;
    innerWidth?: number;
    innerHeight?: number;
  }) {
    reducedMotion = options?.reducedMotion ?? false;
    prefersDark = options?.prefersDark ?? false;
    root = createFakeRoot();

    const innerWidth = options?.innerWidth ?? 1440;
    const innerHeight = options?.innerHeight ?? 900;

    const matchMedia = vi.fn((query: string) => ({
      matches:
        query === '(prefers-reduced-motion: reduce)'
          ? reducedMotion
          : query === '(prefers-color-scheme: dark)'
            ? prefersDark
            : false,
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));

    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      writable: true,
      value: {
        innerWidth,
        innerHeight,
        matchMedia,
      },
    });

    const docObj: {
      documentElement: FakeRoot;
      startViewTransition?: ReturnType<typeof vi.fn>;
    } = {
      documentElement: root,
    };

    if (options?.withViewTransition !== false) {
      startViewTransitionMock = vi.fn((cb: () => void) => {
        cb();
        return {
          ready: Promise.resolve(),
          finished: Promise.resolve(),
          skipTransition: vi.fn(),
        } satisfies ViewTransitionHandle;
      });
      docObj.startViewTransition = startViewTransitionMock;
    } else {
      startViewTransitionMock = undefined;
    }

    Object.defineProperty(globalThis, 'document', {
      configurable: true,
      writable: true,
      value: docObj,
    });

    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      writable: true,
      value: createMemoryStorage(),
    });
  }

  beforeEach(() => {
    installBrowserEnv({ withViewTransition: true });
  });

  afterEach(() => {
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      writable: true,
      value: originalWindow,
    });
    Object.defineProperty(globalThis, 'document', {
      configurable: true,
      writable: true,
      value: originalDocument,
    });
    Object.defineProperty(globalThis, 'localStorage', {
      configurable: true,
      writable: true,
      value: originalLocalStorage,
    });
    vi.restoreAllMocks();
  });

  it('triggers startViewTransition and animates ::view-transition-new(root) with exact clipPath radius', async () => {
    const ready = createDeferred<void>();
    const finished = createDeferred<void>();
    startViewTransitionMock!.mockImplementation((cb: () => void) => {
      cb();
      return {
        ready: ready.promise,
        finished: finished.promise,
        skipTransition: vi.fn(),
      };
    });

    const controller = createThemeTransitionController();
    const commits: Array<{ mode: ThemeMode; resolved: ResolvedTheme; sync: boolean }> = [];

    const nextResolved = persistAndApplyTheme(
      controller,
      'light',
      'dark',
      { clientX: 1320, clientY: 28 },
      (mode, resolved, sync) => commits.push({ mode, resolved, sync }),
    );

    expect(nextResolved).toBe('dark');
    expect(startViewTransitionMock).toHaveBeenCalledTimes(1);
    expect(commits).toEqual([{ mode: 'dark', resolved: 'dark', sync: true }]);
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe('dark');
    expect(root.getAttribute('data-theme')).toBe('dark');
    expect(root.classList.contains('dark')).toBe(true);
    expect(root.getAttribute('data-theme-switching')).toBe('true');
    expect(root.animate).not.toHaveBeenCalled();

    ready.resolve();
    await flushMicrotasks();

    const expectedRadius = computeRevealRadius(1320, 28, 1440, 900);
    expect(root.animate).toHaveBeenCalledTimes(1);
    expect(root.animate).toHaveBeenCalledWith(
      {
        clipPath: [
          'circle(0px at 1320px 28px)',
          `circle(${expectedRadius}px at 1320px 28px)`,
        ],
      },
      {
        duration: THEME_REVEAL_DURATION_MS,
        easing: THEME_REVEAL_EASING,
        pseudoElement: '::view-transition-new(root)',
      },
    );

    finished.resolve();
    await flushMicrotasks();
    expect(root.getAttribute('data-theme-switching')).toBeNull();
  });

  it('resolves transition origin from mouse coordinates, keyboard element rect, or top-right fallback', () => {
    // 1. Mouse click coordinates
    expect(resolveTransitionOrigin({ clientX: 1200, clientY: 44 })).toEqual({ x: 1200, y: 44 });

    // 2. Keyboard activation on button (clientX=0, clientY=0 -> currentTarget bounding rect center)
    const keyboardEvent = {
      clientX: 0,
      clientY: 0,
      currentTarget: {
        getBoundingClientRect: () => ({ left: 1280, top: 10, width: 80, height: 28 }),
      } as unknown as EventTarget,
    };
    expect(resolveTransitionOrigin(keyboardEvent)).toEqual({ x: 1320, y: 24 });

    // 3. Direct DOM element trigger
    const elementTrigger = {
      getBoundingClientRect: () => ({ left: 400, top: 200, width: 100, height: 40 }),
    } as unknown as HTMLElement;
    expect(resolveTransitionOrigin(elementTrigger)).toEqual({ x: 450, y: 220 });

    // 4. Fallback to top-right viewport when no trigger is supplied
    expect(resolveTransitionOrigin(undefined)).toEqual({ x: 1392, y: 24 });
  });

  it('skips startViewTransition and switches immediately when prefers-reduced-motion is reduce', () => {
    installBrowserEnv({ withViewTransition: true, reducedMotion: true });

    const controller = createThemeTransitionController();
    const commits: Array<{ mode: ThemeMode; resolved: ResolvedTheme; sync: boolean }> = [];

    persistAndApplyTheme(
      controller,
      'light',
      'dark',
      { clientX: 1300, clientY: 24 },
      (mode, resolved, sync) => commits.push({ mode, resolved, sync }),
    );

    expect(startViewTransitionMock).not.toHaveBeenCalled();
    expect(root.animate).not.toHaveBeenCalled();
    expect(commits).toEqual([{ mode: 'dark', resolved: 'dark', sync: false }]);
    expect(root.getAttribute('data-theme')).toBe('dark');
    expect(root.classList.contains('dark')).toBe(true);
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe('dark');
  });

  it('gracefully degrades and persists to localStorage when startViewTransition is unsupported', () => {
    installBrowserEnv({ withViewTransition: false });

    const controller = createThemeTransitionController();
    const commits: Array<{ mode: ThemeMode; resolved: ResolvedTheme; sync: boolean }> = [];

    persistAndApplyTheme(
      controller,
      'dark',
      'light',
      { clientX: 1200, clientY: 24 },
      (mode, resolved, sync) => commits.push({ mode, resolved, sync }),
    );

    expect(commits).toEqual([{ mode: 'light', resolved: 'light', sync: false }]);
    expect(root.getAttribute('data-theme')).toBe('light');
    expect(root.classList.contains('dark')).toBe(false);
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe('light');
  });

  it('handles rapid consecutive theme toggles cleanly without stale animations or stuck flags', async () => {
    const ready1 = createDeferred<void>();
    const finished1 = createDeferred<void>();
    const skip1 = vi.fn();

    const ready2 = createDeferred<void>();
    const finished2 = createDeferred<void>();
    const skip2 = vi.fn();

    let call = 0;
    startViewTransitionMock!.mockImplementation((cb: () => void) => {
      cb();
      call += 1;
      return call === 1
        ? { ready: ready1.promise, finished: finished1.promise, skipTransition: skip1 }
        : { ready: ready2.promise, finished: finished2.promise, skipTransition: skip2 };
    });

    const controller = createThemeTransitionController();

    // First click: light -> dark
    persistAndApplyTheme(
      controller,
      'light',
      'dark',
      { clientX: 1300, clientY: 24 },
      () => undefined,
    );

    // Second rapid click before first transition finishes: dark -> light
    persistAndApplyTheme(
      controller,
      'dark',
      'light',
      { clientX: 1310, clientY: 26 },
      () => undefined,
    );

    expect(skip1).toHaveBeenCalledTimes(1);
    expect(root.getAttribute('data-theme')).toBe('light');
    expect(root.classList.contains('dark')).toBe(false);

    // Stale ready1/finished1 resolving must NOT trigger animation or clear active switching flag
    ready1.resolve();
    finished1.resolve();
    await flushMicrotasks();
    expect(root.animate).not.toHaveBeenCalled();
    expect(root.getAttribute('data-theme-switching')).toBe('true');

    // Second transition resolves and animates with second click coordinates
    ready2.resolve();
    await flushMicrotasks();
    expect(root.animate).toHaveBeenCalledTimes(1);
    expect(root.animate.mock.calls[0]?.[0]).toEqual({
      clipPath: [
        'circle(0px at 1310px 26px)',
        `circle(${computeRevealRadius(1310, 26, 1440, 900)}px at 1310px 26px)`,
      ],
    });

    finished2.resolve();
    await flushMicrotasks();
    expect(root.getAttribute('data-theme-switching')).toBeNull();
    expect(skip2).not.toHaveBeenCalled();
  });

  it('skips View Transition when resolved visual theme does not change (e.g. system -> light on light OS)', () => {
    installBrowserEnv({ withViewTransition: true, prefersDark: false });

    const controller = createThemeTransitionController();
    const commits: Array<{ mode: ThemeMode; resolved: ResolvedTheme; sync: boolean }> = [];

    persistAndApplyTheme(
      controller,
      'light',
      'light',
      { clientX: 1300, clientY: 24 },
      (mode, resolved, sync) => commits.push({ mode, resolved, sync }),
    );

    expect(startViewTransitionMock).not.toHaveBeenCalled();
    expect(commits).toEqual([{ mode: 'light', resolved: 'light', sync: false }]);
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe('light');
  });

  it('renders ThemeProvider cleanly and exposes initial resolved theme from localStorage', () => {
    localStorage.setItem(THEME_STORAGE_KEY, 'dark');

    function Probe() {
      const { mode, resolved } = useTheme();
      return <span data-mode={mode} data-resolved={resolved} />;
    }

    const html = renderToStaticMarkup(
      <ThemeProvider>
        <Probe />
      </ThemeProvider>,
    );

    expect(html).toContain('data-mode="dark"');
    expect(html).toContain('data-resolved="dark"');
  });
});
