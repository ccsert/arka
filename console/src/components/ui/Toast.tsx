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
import { AlertCircle, Check, CheckCircle2, Copy, Info, X } from 'lucide-react';
import { copyToClipboard, extractErrorInfo } from '../../lib/clipboard';
import { useI18n } from '../../lib/i18n';

export type ToastTone = 'success' | 'error' | 'info';

export interface ToastAction {
  label: string;
  onClick: () => void;
}

export interface ToastOptions {
  tone?: ToastTone;
  title: string;
  description?: string;
  requestId?: string;
  action?: ToastAction;
  durationMs?: number;
}

interface ToastRecord extends Required<Pick<ToastOptions, 'tone' | 'title'>> {
  id: string;
  description?: string;
  requestId?: string;
  action?: ToastAction;
  durationMs: number;
}

interface ToastContextValue {
  push: (options: ToastOptions) => string;
  success: (title: string, options?: Omit<ToastOptions, 'tone' | 'title'>) => string;
  error: (title: string, options?: Omit<ToastOptions, 'tone' | 'title'>) => string;
  info: (title: string, options?: Omit<ToastOptions, 'tone' | 'title'>) => string;
  apiError: (err: unknown, fallbackTitle?: string) => string;
  dismiss: (id: string) => void;
}

const ToastContext = createContext<ToastContextValue | null>(null);

const MAX_TOASTS = 5;

export function ToastProvider({ children }: { children: ReactNode }) {
  const { t } = useI18n();
  const [toasts, setToasts] = useState<ToastRecord[]>([]);
  const seqRef = useRef(0);

  const dismiss = useCallback((id: string) => {
    setToasts((prev) => prev.filter((item) => item.id !== id));
  }, []);

  const push = useCallback((options: ToastOptions): string => {
    const id = `toast-${Date.now()}-${++seqRef.current}`;
    const tone = options.tone ?? 'info';
    const durationMs = options.durationMs ?? (tone === 'error' ? 6500 : 3800);
    setToasts((prev) => [
      ...prev.slice(-(MAX_TOASTS - 1)),
      {
        id,
        tone,
        title: options.title,
        description: options.description,
        requestId: options.requestId,
        action: options.action,
        durationMs,
      },
    ]);
    return id;
  }, []);

  const success = useCallback(
    (title: string, options?: Omit<ToastOptions, 'tone' | 'title'>) =>
      push({ ...options, tone: 'success', title }),
    [push],
  );

  const error = useCallback(
    (title: string, options?: Omit<ToastOptions, 'tone' | 'title'>) =>
      push({ ...options, tone: 'error', title }),
    [push],
  );

  const info = useCallback(
    (title: string, options?: Omit<ToastOptions, 'tone' | 'title'>) =>
      push({ ...options, tone: 'info', title }),
    [push],
  );

  const apiError = useCallback(
    (err: unknown, fallbackTitle?: string) => {
      const infoObj = extractErrorInfo(err, t('toast.errorFallback'));
      return push({
        tone: 'error',
        title: fallbackTitle ?? t('toast.errorTitle'),
        description: infoObj.message,
        requestId: infoObj.requestId,
      });
    },
    [push, t],
  );

  const value = useMemo<ToastContextValue>(
    () => ({ push, success, error, info, apiError, dismiss }),
    [push, success, error, info, apiError, dismiss],
  );

  return (
    <ToastContext.Provider value={value}>
      {children}
      <div
        aria-live="polite"
        aria-atomic="false"
        className="pointer-events-none fixed right-4 bottom-4 z-[70] flex w-[calc(100vw-2rem)] max-w-sm flex-col gap-2"
      >
        {toasts.map((item) => (
          <ToastCard key={item.id} item={item} onDismiss={() => dismiss(item.id)} />
        ))}
      </div>
    </ToastContext.Provider>
  );
}

function ToastCard({ item, onDismiss }: { item: ToastRecord; onDismiss: () => void }) {
  const { t } = useI18n();
  const [paused, setPaused] = useState(false);
  const [copiedId, setCopiedId] = useState(false);

  useEffect(() => {
    if (paused || item.durationMs <= 0) return;
    const timer = window.setTimeout(onDismiss, item.durationMs);
    return () => window.clearTimeout(timer);
  }, [paused, item.durationMs, onDismiss]);

  const toneVars =
    item.tone === 'success'
      ? {
          icon: CheckCircle2,
          color: 'var(--status-success-text)',
          border: 'var(--status-success-border)',
          accentBg: 'var(--status-success-bg)',
        }
      : item.tone === 'error'
        ? {
            icon: AlertCircle,
            color: 'var(--status-danger-text)',
            border: 'var(--status-danger-border)',
            accentBg: 'var(--status-danger-bg)',
          }
        : {
            icon: Info,
            color: 'var(--status-info-text)',
            border: 'var(--status-info-border)',
            accentBg: 'var(--status-info-bg)',
          };

  const Icon = toneVars.icon;

  return (
    <div
      role={item.tone === 'error' ? 'alert' : 'status'}
      onMouseEnter={() => setPaused(true)}
      onMouseLeave={() => setPaused(false)}
      className="lin-popover lin-toast-animate pointer-events-auto flex items-start gap-2.5 rounded-lg p-3 text-xs"
      style={{
        borderColor: toneVars.border,
      }}
    >
      <span
        className="mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-md"
        style={{ backgroundColor: toneVars.accentBg, color: toneVars.color }}
      >
        <Icon className="h-3.5 w-3.5" />
      </span>

      <div className="min-w-0 flex-1 space-y-1">
        <div className="font-medium leading-snug" style={{ color: 'var(--text-primary)' }}>
          {item.title}
        </div>
        {item.description && (
          <div className="break-words text-[11px] leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
            {item.description}
          </div>
        )}
        {item.requestId && (
          <div className="flex items-center gap-1.5 font-mono text-[10px]" style={{ color: 'var(--text-muted)' }}>
            <span className="truncate">Request ID: {item.requestId}</span>
            <button
              type="button"
              onClick={() => {
                void copyToClipboard(item.requestId ?? '').then((ok) => {
                  if (ok) setCopiedId(true);
                });
              }}
              aria-label={copiedId ? t('common.copied') : t('common.copy')}
              title={copiedId ? t('common.copied') : t('common.copy')}
              className="inline-flex shrink-0 cursor-pointer items-center rounded p-0.5 transition-colors hover:bg-[var(--bg-hover)]"
              style={{ color: copiedId ? 'var(--status-success-text)' : 'var(--text-muted)' }}
            >
              {copiedId ? <Check className="h-2.5 w-2.5" /> : <Copy className="h-2.5 w-2.5" />}
            </button>
          </div>
        )}
        {item.action && (
          <div className="pt-0.5">
            <button
              type="button"
              onClick={() => {
                item.action?.onClick();
                onDismiss();
              }}
              className="cursor-pointer text-[11px] font-medium hover:underline"
              style={{ color: 'var(--accent-text)' }}
            >
              {item.action.label}
            </button>
          </div>
        )}
      </div>

      <button
        type="button"
        onClick={onDismiss}
        aria-label={t('common.close')}
        title={t('common.close')}
        className="shrink-0 cursor-pointer rounded p-0.5 transition-colors hover:bg-[var(--bg-hover)]"
        style={{ color: 'var(--text-muted)' }}
      >
        <X className="h-3.5 w-3.5" />
      </button>
    </div>
  );
}

export function useToast(): ToastContextValue {
  const ctx = useContext(ToastContext);
  if (!ctx) throw new Error('useToast must be used inside ToastProvider');
  return ctx;
}
