import type { ReactNode } from 'react';
import { Inbox } from 'lucide-react';

export function EmptyState({
  icon,
  title,
  description,
  action,
  compact = false,
}: {
  icon?: ReactNode;
  title: string;
  description?: string;
  action?: ReactNode;
  compact?: boolean;
}) {
  return (
    <div
      className={`flex flex-col items-center justify-center text-center ${
        compact ? 'px-4 py-8' : 'px-6 py-14'
      }`}
    >
      <span
        className="mb-3 flex h-10 w-10 items-center justify-center rounded-lg border"
        style={{
          backgroundColor: 'var(--bg-subtle)',
          borderColor: 'var(--border-subtle)',
          boxShadow: 'var(--shadow-card-highlight)',
          color: 'var(--text-muted)',
        }}
      >
        {icon ?? <Inbox className="h-4 w-4" />}
      </span>
      <div className="text-[13px] font-medium" style={{ color: 'var(--text-primary)' }}>
        {title}
      </div>
      {description && (
        <p className="mt-1 max-w-sm text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
          {description}
        </p>
      )}
      {action && <div className="mt-3.5">{action}</div>}
    </div>
  );
}
