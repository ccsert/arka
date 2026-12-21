import type { ReactNode } from 'react';

export interface SectionToolbarProps {
  icon?: ReactNode;
  title: ReactNode;
  count?: number;
  subtitle?: ReactNode;
  actions?: ReactNode;
  className?: string;
}

/**
 * Canonical full-bleed sub-header strip used inside tabbed pages so every tab
 * shares the exact same height, surface tone, typography, and action alignment.
 */
export function SectionToolbar({
  icon,
  title,
  count,
  subtitle,
  actions,
  className = '',
}: SectionToolbarProps) {
  return (
    <div
      className={`flex min-h-11 flex-wrap items-center justify-between gap-3 border-b px-6 py-3 ${className}`}
      style={{
        backgroundColor: 'var(--bg-subtle)',
        borderColor: 'var(--border-subtle)',
      }}
    >
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-2">
          {icon && (
            <span className="shrink-0" style={{ color: 'var(--text-muted)' }}>
              {icon}
            </span>
          )}
          <h2
            className="text-[13px] font-semibold tracking-[-0.01em]"
            style={{ color: 'var(--text-primary)' }}
          >
            {title}
          </h2>
          {typeof count === 'number' && (
            <span
              className="tabular-nums rounded border px-1.5 py-0.25 font-mono text-[10px] font-medium"
              style={{
                borderColor: 'var(--border-subtle)',
                backgroundColor: 'var(--bg-surface)',
                color: 'var(--text-muted)',
              }}
            >
              {count}
            </span>
          )}
        </div>
        {subtitle && (
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {subtitle}
          </p>
        )}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}
