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
      className={`lin-page-title ${bordered ? 'border-b' : ''} ${className}`}
      style={{ borderColor: 'var(--border-subtle)' }}
    >
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-2.5">
          <h1
            className="text-[18px] leading-7 font-semibold tracking-tight"
            style={{ color: 'var(--text-primary)' }}
          >
            {title}
          </h1>
          {meta}
        </div>
        {subtitle && (
          <p className="mt-0.5 max-w-3xl text-xs leading-5" style={{ color: 'var(--text-muted)' }}>
            {subtitle}
          </p>
        )}
      </div>
      {actions && <div className="flex max-w-full flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}
