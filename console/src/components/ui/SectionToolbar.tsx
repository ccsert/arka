import type { ReactNode } from 'react';

export interface SectionToolbarProps {
  icon?: ReactNode;
  title?: ReactNode;
  filters?: ReactNode;
  count?: number;
  subtitle?: ReactNode;
  actions?: ReactNode;
  className?: string;
}

// Supply a title for distinct subsections only. The active tab already labels its panel.
export function SectionToolbar({
  icon,
  title,
  filters,
  count,
  subtitle,
  actions,
  className = '',
}: SectionToolbarProps) {
  if (!title && !filters && !subtitle && !actions) return null;
  return (
    <div
      className={`flex min-h-11 flex-wrap items-center justify-between gap-2 border-b px-4 py-2 md:px-6 ${className}`}
      style={{
        backgroundColor: 'var(--bg-surface)',
        borderColor: 'var(--border-subtle)',
      }}
    >
      <div className="min-w-0 flex-1">
        {filters}
        {title && <div className="flex flex-wrap items-center gap-2">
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
        </div>}
        {subtitle && (
          <p className="max-w-4xl text-xs leading-5" style={{ color: 'var(--text-muted)' }}>
            {subtitle}
          </p>
        )}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}
