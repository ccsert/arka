import type { ReactNode } from 'react';

export interface PageHeaderProps {
  title: ReactNode;
  subtitle?: ReactNode;
  meta?: ReactNode;
  actions?: ReactNode;
  bordered?: boolean;
  className?: string;
}

/**
 * Canonical full-bleed page header ensuring identical vertical rhythm,
 * typography hierarchy, and right-aligned actions across all Console pages.
 */
export function PageHeader({
  title,
  subtitle,
  meta,
  actions,
  bordered = true,
  className = '',
}: PageHeaderProps) {
  return (
    <div
      className={`flex flex-wrap items-center justify-between gap-2 px-4 py-3 md:px-6 ${
        bordered ? 'border-b' : ''
      } ${className}`}
      style={{ borderColor: 'var(--border-subtle)' }}
    >
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-2.5">
          <h1
            className="text-[19px] font-semibold tracking-[-0.02em]"
            style={{ color: 'var(--text-primary)' }}
          >
            {title}
          </h1>
          {meta}
        </div>
        {subtitle && (
          <p className="mt-0.5 text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
            {subtitle}
          </p>
        )}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}
