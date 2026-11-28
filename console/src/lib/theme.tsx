import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { flushSync } from 'react-dom';

export type ThemeMode = 'light' | 'dark' | 'system';
export type ResolvedTheme = 'light' | 'dark';

export const THEME_STORAGE_KEY = 'arka_theme';
export const THEME_REVEAL_DURATION_MS = 500;
export const THEME_REVEAL_EASING = 'cubic-bezier(0.22, 1, 0.36, 1)';

export interface ThemeTransitionOrigin {
  x: number;
  y: number;
}

export type ThemeTransitionTrigger =
  | ThemeTransitionOrigin
  | {
      clientX?: number;
      clientY?: number;
      currentTarget?: EventTarget | null;
      target?: EventTarget | null;
    }
  | HTMLElement
  | null
  | undefined;

export interface ViewTransitionHandle {
  ready: Promise<void>;
  finished: Promise<void>;
  updateCallbackDone?: Promise<void>;
  skipTransition?: () => void;
}

type DocumentWithViewTransition = Document & {
  startViewTransition?: (callback: () => void | Promise<void>) => ViewTransitionHandle;
};

interface ThemeContextValue {
  mode: ThemeMode;
  resolved: ResolvedTheme;
  setMode: (mode: ThemeMode, trigger?: ThemeTransitionTrigger) => void;
  toggle: (trigger?: ThemeTransitionTrigger) => void;
}

const ThemeContext = createContext<ThemeContextValue | null>(null);

function safeStorageGet(key: string): string | null {
  try {
    if (typeof localStorage === 'undefined') return null;
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function safeStorageSet(key: string, value: string): void {
  try {
    if (typeof localStorage === 'undefined') return;
    localStorage.setItem(key, value);
  } catch {
    // Ignore storage quota / privacy mode failures.
  }
}

export function resolveTheme(mode: ThemeMode): ResolvedTheme {
  if (mode === 'light' || mode === 'dark') return mode;
  if (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-color-scheme: dark)').matches
  ) {
    return 'dark';
  }
  return 'light';
}

export function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
    return false;
  }
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

export function applyThemeToDom(next: ResolvedTheme): void {
  if (typeof document === 'undefined') return;
  const root = document.documentElement;
  root.setAttribute('data-theme', next);
  root.classList.toggle('dark', next === 'dark');
}

function isElementWithRect(
  value: unknown,
): value is { getBoundingClientRect: () => Pick<DOMRect, 'left' | 'top' | 'width' | 'height'> } {
  return (
    typeof value === 'object' &&
    value !== null &&
    'getBoundingClientRect' in value &&
    typeof (value as { getBoundingClientRect?: unknown }).getBoundingClientRect === 'function'
  );
}

function isTransitionOrigin(value: ThemeTransitionTrigger): value is ThemeTransitionOrigin {
  return (
    typeof value === 'object' &&
    value !== null &&
    'x' in value &&
    'y' in value &&
    typeof value.x === 'number' &&
    typeof value.y === 'number'
  );
}

export function resolveTransitionOrigin(trigger?: ThemeTransitionTrigger): ThemeTransitionOrigin {
  const viewportWidth = typeof window !== 'undefined' ? window.innerWidth : 0;
  const viewportHeight = typeof window !== 'undefined' ? window.innerHeight : 0;
  const fallback: ThemeTransitionOrigin = {
    x: Math.max(0, viewportWidth - 48),
    y: Math.min(24, viewportHeight),
  };

  if (!trigger) return fallback;

  if (isTransitionOrigin(trigger)) {
    return Number.isFinite(trigger.x) && Number.isFinite(trigger.y)
      ? { x: trigger.x, y: trigger.y }
      : fallback;
  }

  if (isElementWithRect(trigger)) {
    const rect = trigger.getBoundingClientRect();
    if (rect.width > 0 || rect.height > 0) {
      return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 };
    }
    return fallback;
  }

  const clientX = trigger.clientX;
  const clientY = trigger.clientY;
  if (
    typeof clientX === 'number' &&
    typeof clientY === 'number' &&
    Number.isFinite(clientX) &&
    Number.isFinite(clientY) &&
    (clientX !== 0 || clientY !== 0)
  ) {
    return { x: clientX, y: clientY };
  }

  if (isElementWithRect(trigger.currentTarget)) {
    const rect = trigger.currentTarget.getBoundingClientRect();
    if (rect.width > 0 || rect.height > 0) {
      return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 };
    }
  }

  if (isElementWithRect(trigger.target)) {
    const rect = trigger.target.getBoundingClientRect();
    if (rect.width > 0 || rect.height > 0) {
      return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 };
    }
  }

  return fallback;
}

export function computeRevealRadius(
  x: number,
  y: number,
  viewportWidth: number,
  viewportHeight: number,
): number {
  return Math.hypot(Math.max(x, viewportWidth - x), Math.max(y, viewportHeight - y));
}

export interface ThemeTransitionParams {
  currentResolved: ResolvedTheme;
  nextResolved: ResolvedTheme;
  trigger?: ThemeTransitionTrigger;
  commitSync: () => void;
  commitImmediate: () => void;
}

export interface ThemeTransitionController {
  run: (params: ThemeTransitionParams) => void;
  dispose: () => void;
}

export function createThemeTransitionController(): ThemeTransitionController {
  let activeSeq = 0;
  let activeTransition: ViewTransitionHandle | null = null;
  let activeAnimation: Animation | null = null;

  const clearSwitchingFlag = () => {
    if (typeof document !== 'undefined') {
      document.documentElement.removeAttribute('data-theme-switching');
    }
  };

  const cancelActive = () => {
    if (activeAnimation) {
      try {
        activeAnimation.cancel();
      } catch {
        // Ignore already-settled animation cleanup errors.
      }
      activeAnimation = null;
    }
    if (activeTransition) {
      const prev = activeTransition;
      activeTransition = null;
      try {
        prev.skipTransition?.();
      } catch {
        // Ignore already-settled transition cleanup errors.
      }
    }
    clearSwitchingFlag();
  };

  const run = ({
    currentResolved,
    nextResolved,
    trigger,
    commitSync,
    commitImmediate,
  }: ThemeTransitionParams) => {
    const seq = ++activeSeq;
    cancelActive();

    if (
      currentResolved === nextResolved ||
      typeof document === 'undefined' ||
      typeof window === 'undefined' ||
      prefersReducedMotion()
    ) {
      commitImmediate();
      return;
    }

    const doc = document as DocumentWithViewTransition;
    if (typeof doc.startViewTransition !== 'function') {
      commitImmediate();
      return;
    }

    const origin = resolveTransitionOrigin(trigger);
    const endRadius = computeRevealRadius(
      origin.x,
      origin.y,
      window.innerWidth,
      window.innerHeight,
    );

    const root = document.documentElement;
    let committed = false;

    const safeCommit = () => {
      if (committed) return;
      committed = true;
      root.setAttribute('data-theme-switching', 'true');
      commitSync();
    };

    let transition: ViewTransitionHandle;
    try {
      transition = doc.startViewTransition(() => {
        safeCommit();
      });
    } catch {
      clearSwitchingFlag();
      if (!committed) {
        commitImmediate();
      }
      return;
    }

    activeTransition = transition;

    Promise.resolve(transition.ready)
      .then(() => {
        if (seq !== activeSeq) return;
        if (typeof root.animate !== 'function') return;

        const animation = root.animate(
          {
            clipPath: [
              `circle(0px at ${origin.x}px ${origin.y}px)`,
              `circle(${endRadius}px at ${origin.x}px ${origin.y}px)`,
            ],
          },
          {
            duration: THEME_REVEAL_DURATION_MS,
            easing: THEME_REVEAL_EASING,
            pseudoElement: '::view-transition-new(root)',
          },
        );
        activeAnimation = animation;
      })
      .catch(() => {
        if (seq === activeSeq) {
          clearSwitchingFlag();
        }
      });

    Promise.resolve(transition.finished)
      .catch(() => {
        // Ignore aborted transition rejections.
      })
      .finally(() => {
        if (seq === activeSeq) {
          activeTransition = null;
          activeAnimation = null;
          clearSwitchingFlag();
        }
      });
  };

  const dispose = () => {
    activeSeq += 1;
    cancelActive();
  };

  return { run, dispose };
}

export function persistAndApplyTheme(
  controller: ThemeTransitionController,
  currentResolved: ResolvedTheme,
  nextMode: ThemeMode,
  trigger: ThemeTransitionTrigger,
  commitState: (mode: ThemeMode, resolved: ResolvedTheme, sync: boolean) => void,
): ResolvedTheme {
  safeStorageSet(THEME_STORAGE_KEY, nextMode);
  const nextResolved = resolveTheme(nextMode);

  controller.run({
    currentResolved,
    nextResolved,
    trigger,
    commitSync: () => {
      applyThemeToDom(nextResolved);
      commitState(nextMode, nextResolved, true);
    },
    commitImmediate: () => {
      applyThemeToDom(nextResolved);
      commitState(nextMode, nextResolved, false);
    },
  });

  return nextResolved;
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [mode, setModeState] = useState<ThemeMode>(() => {
    const saved = safeStorageGet(THEME_STORAGE_KEY);
    if (saved === 'light' || saved === 'dark' || saved === 'system') return saved;
    return 'system';
  });
  const [resolved, setResolved] = useState<ResolvedTheme>(() => resolveTheme(mode));
  const resolvedRef = useRef<ResolvedTheme>(resolved);
  resolvedRef.current = resolved;
  const controllerRef = useRef<ThemeTransitionController | null>(null);
  if (!controllerRef.current) {
    controllerRef.current = createThemeTransitionController();
  }

  useEffect(() => {
    const controller = controllerRef.current;
    return () => {
      controller?.dispose();
    };
  }, []);

  useEffect(() => {
    const apply = () => {
      const next = resolveTheme(mode);
      resolvedRef.current = next;
      setResolved(next);
      applyThemeToDom(next);
    };
    apply();

    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return;
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = () => {
      if (mode === 'system') apply();
    };
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, [mode]);

  const setMode = useCallback((next: ThemeMode, trigger?: ThemeTransitionTrigger) => {
    const controller = controllerRef.current;
    if (!controller) return;
    const nextResolved = persistAndApplyTheme(
      controller,
      resolvedRef.current,
      next,
      trigger,
      (committedMode, committedResolved, sync) => {
        if (sync) {
          flushSync(() => {
            setModeState(committedMode);
            setResolved(committedResolved);
          });
        } else {
          setModeState(committedMode);
          setResolved(committedResolved);
        }
      },
    );
    resolvedRef.current = nextResolved;
  }, []);

  const toggle = useCallback(
    (trigger?: ThemeTransitionTrigger) => {
      setMode(resolvedRef.current === 'dark' ? 'light' : 'dark', trigger);
    },
    [setMode],
  );

  const value = useMemo<ThemeContextValue>(
    () => ({ mode, resolved, setMode, toggle }),
    [mode, resolved, setMode, toggle],
  );

  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>;
}

export function useTheme(): ThemeContextValue {
  const ctx = useContext(ThemeContext);
  if (!ctx) throw new Error('useTheme must be used within ThemeProvider');
  return ctx;
}
