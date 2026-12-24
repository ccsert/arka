import type { ReactNode } from 'react';

export type StatusTone = 'success' | 'warning' | 'danger' | 'info' | 'neutral';

const TONE_MAP: Record<
  StatusTone,
  { base: string; text: string; bg: string; border: string }
> = {
  success: {
    base: 'var(--status-success-base)',
    text: 'var(--status-success-text)',
    bg: 'var(--status-success-bg)',
    border: 'var(--status-success-border)',
  },
  warning: {
    base: 'var(--status-warning-base)',
    text: 'var(--status-warning-text)',
    bg: 'var(--status-warning-bg)',
    border: 'var(--status-warning-border)',
  },
  danger: {
    base: 'var(--status-danger-base)',
    text: 'var(--status-danger-text)',
    bg: 'var(--status-danger-bg)',
    border: 'var(--status-danger-border)',
  },
  info: {
    base: 'var(--status-info-base)',
    text: 'var(--status-info-text)',
    bg: 'var(--status-info-bg)',
    border: 'var(--status-info-border)',
  },
  neutral: {
    base: 'var(--text-muted)',
    text: 'var(--text-secondary)',
    bg: 'var(--bg-subtle)',
    border: 'var(--border-subtle)',
  },
};

export function StatusBadge({
  tone = 'neutral',
  variant = 'pill',
  dot = true,
  pulse = false,
  className = '',
  children,
}: {
  tone?: StatusTone;
  variant?: 'pill' | 'dot';
  dot?: boolean;
  pulse?: boolean;
  className?: string;
  children: ReactNode;
}) {
  const palette = TONE_MAP[tone];

  if (variant === 'dot') {
    return (
      <span
        className={`inline-flex items-center gap-1.5 text-xs font-medium ${className}`}
        style={{ color: tone === 'neutral' ? 'var(--text-secondary)' : palette.text }}
      >
        {dot && (
          <span
            className={`h-1.5 w-1.5 shrink-0 rounded-full ${pulse ? 'motion-safe:animate-pulse' : ''}`}
            style={{ backgroundColor: palette.base }}
          />
        )}
        <span>{children}</span>
      </span>
    );
  }

  return (
    <span
      className={`inline-flex items-center gap-1.5 rounded border px-1.5 py-0.5 text-[11px] font-medium ${className}`}
      style={{
        backgroundColor: palette.bg,
        borderColor: palette.border,
        color: palette.text,
      }}
    >
      {dot && (
        <span
          className={`h-1.5 w-1.5 shrink-0 rounded-full ${pulse ? 'motion-safe:animate-pulse' : ''}`}
          style={{ backgroundColor: palette.base }}
        />
      )}
      <span className="inline-flex items-center gap-1">{children}</span>
    </span>
  );
}
