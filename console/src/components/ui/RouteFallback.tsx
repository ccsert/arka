import { useI18n } from '../../lib/i18n';
import { ArkaMark } from './ArkaMark';

export interface RouteFallbackProps {
  /** Render centered full-viewport loading shell (used outside Layout, e.g. auth init / login). */
  fullScreen?: boolean;
  /** Optional accessible status label override (defaults to localized common.loading). */
  label?: string;
}

/**
 * Precision Vault Cobalt route transition skeleton.
 * Theme-aware via CSS variables (--bg-app, --bg-surface, --border-subtle, --accent)
 * with zero white flash across both Light and Dark themes.
 */
export function RouteFallback({ fullScreen = false, label }: RouteFallbackProps) {
  const { t } = useI18n();
  const statusLabel = label ?? t('common.loading');

  if (fullScreen) {
    return (
      <div
        role="status"
        aria-live="polite"
        aria-label={statusLabel}
        data-testid="route-fallback"
        data-mode="fullscreen"
        className="relative flex min-h-screen flex-col items-center justify-center px-6"
        style={{ backgroundColor: 'var(--bg-app)', color: 'var(--text-muted)' }}
      >
        <div className="fixed inset-x-0 top-0 h-[2px] overflow-hidden">
          <div className="arka-route-bar h-full w-1/3" />
        </div>
        <div
          className="flex items-center gap-3 rounded-lg border px-4 py-2.5 text-xs font-medium"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
            boxShadow: 'var(--shadow-canvas)',
          }}
        >
          <ArkaMark size={18} className="shrink-0 motion-safe:animate-pulse" />
          <span className="font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            Arka
          </span>
          <span style={{ color: 'var(--text-muted)' }}>{statusLabel}</span>
        </div>
      </div>
    );
  }

  return (
    <div
      role="status"
      aria-live="polite"
      aria-label={statusLabel}
      data-testid="route-fallback"
      data-mode="inline"
      className="relative flex min-h-full flex-col"
      style={{ backgroundColor: 'var(--bg-surface)' }}
    >
      {/* Top 2px Precision Cobalt indeterminate hairline */}
      <div className="h-[2px] w-full overflow-hidden">
        <div className="arka-route-bar h-full w-1/3" />
      </div>

      {/* Page header skeleton */}
      <div
        className="flex items-center justify-between gap-4 border-b px-4 py-4 md:px-6"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div className="space-y-2">
          <div
            className="h-4 w-40 motion-safe:animate-pulse rounded"
            style={{ backgroundColor: 'var(--bg-active)' }}
          />
          <div
            className="h-3 w-72 max-w-[60vw] motion-safe:animate-pulse rounded"
            style={{ backgroundColor: 'var(--bg-hover)' }}
          />
        </div>
        <div
          className="h-7 w-24 motion-safe:animate-pulse rounded-md"
          style={{ backgroundColor: 'var(--bg-active)' }}
        />
      </div>

      {/* Subtle summary strip skeleton */}
      <div
        className="grid grid-cols-2 divide-x border-b sm:grid-cols-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        {[0, 1, 2, 3].map((idx) => (
          <div
            key={idx}
            className="space-y-2 px-4 py-3.5 md:px-6"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <div
              className="h-2.5 w-16 motion-safe:animate-pulse rounded"
              style={{ backgroundColor: 'var(--bg-hover)' }}
            />
            <div
              className="h-5 w-12 motion-safe:animate-pulse rounded"
              style={{ backgroundColor: 'var(--bg-active)' }}
            />
          </div>
        ))}
      </div>

      {/* List / table rows skeleton */}
      <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
        {[0, 1, 2, 3, 4].map((idx) => (
          <div key={idx} className="flex items-center justify-between gap-4 px-4 py-3.5 md:px-6">
            <div className="flex min-w-0 flex-1 items-center gap-3">
              <div
                className="h-5 w-5 shrink-0 motion-safe:animate-pulse rounded"
                style={{ backgroundColor: 'var(--bg-active)' }}
              />
              <div
                className="h-3.5 motion-safe:animate-pulse rounded"
                style={{
                  backgroundColor: 'var(--bg-active)',
                  width: idx % 2 === 0 ? '42%' : '34%',
                }}
              />
            </div>
            <div
              className="h-3 w-20 motion-safe:animate-pulse rounded"
              style={{ backgroundColor: 'var(--bg-hover)' }}
            />
          </div>
        ))}
      </div>

      <span className="sr-only">{statusLabel}</span>
    </div>
  );
}
