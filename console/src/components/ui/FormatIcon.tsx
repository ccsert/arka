import { useI18n } from '../../lib/i18n';

const FORMAT_COLORS: Record<string, string> = {
  maven: '#d97706',
  npm: '#dc2626',
  pypi: '#2563eb',
  oci: '#0284c7',
  raw: '#059669',
};

export function getFormatColor(format: string): string {
  return FORMAT_COLORS[format.toLowerCase()] ?? '#5e6ad2';
}

/**
 * Crisp 15px/18px vector format marks without bulky colored box backgrounds (Linear style).
 */
export function FormatIcon({
  format,
  size = 'md',
}: {
  format: string;
  size?: 'sm' | 'md' | 'lg';
}) {
  const key = format.toLowerCase();
  const color = getFormatColor(key);
  const svgCls = size === 'sm' ? 'h-3.5 w-3.5' : size === 'lg' ? 'h-5 w-5' : 'h-4 w-4';

  return (
    <span className="inline-flex shrink-0 items-center justify-center" style={{ color }}>
      {key === 'maven' && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls} stroke="currentColor" strokeWidth="1.9">
          <path d="M20.24 12.24a6 6 0 0 0-8.49-8.49L5 10.5V19h8.5z" strokeLinecap="round" strokeLinejoin="round" />
          <line x1="16" y1="8" x2="2" y2="22" strokeLinecap="round" />
        </svg>
      )}
      {key === 'npm' && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls} stroke="currentColor" strokeWidth="1.9">
          <rect x="3" y="5" width="18" height="14" rx="2" />
          <path d="M7.5 15V9.5h3V15M13.5 15V9.5h3.5v3.5h-3.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      )}
      {key === 'pypi' && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls}>
          <path
            d="M12 3c-3.2 0-3 1.4-3 1.4V6.5h3.1v.8H7.5S5 7 5 10.6s2.1 3.4 2.1 3.4h1.3v-1.7s-.1-2.1 2.1-2.1h3.6s2 .03 2-1.9V5.1S16.4 3 12 3Z"
            fill="#3b82f6"
          />
          <path
            d="M12 21c3.2 0 3-1.4 3-1.4v-2.1h-3.1v-.8h4.6s2.5.3 2.5-3.3-2.1-3.4-2.1-3.4h-1.3v1.7s.1 2.1-2.1 2.1H9.9s-2-.03-2 1.9v3.2S7.6 21 12 21Z"
            fill="#eab308"
          />
        </svg>
      )}
      {key === 'oci' && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls} stroke="currentColor" strokeWidth="1.8">
          <rect x="3" y="9" width="4" height="4" rx="0.5" />
          <rect x="8.5" y="9" width="4" height="4" rx="0.5" />
          <rect x="14" y="9" width="4" height="4" rx="0.5" />
          <rect x="8.5" y="4" width="4" height="4" rx="0.5" />
          <path d="M2 14.5h18.5c1 0 1.5.7 1.2 1.7-.7 2.5-3.1 4.3-6.7 4.3H8.5c-3.8 0-6.5-2.2-6.5-6Z" strokeLinejoin="round" />
        </svg>
      )}
      {key === 'raw' && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls} stroke="currentColor" strokeWidth="1.9">
          <path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z" strokeLinejoin="round" />
          <path d="m3.3 7 8.7 5 8.7-5M12 22V12" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      )}
      {!FORMAT_COLORS[key] && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls} stroke="currentColor" strokeWidth="1.9">
          <polygon points="12 2 22 8.5 22 15.5 12 22 2 15.5 2 8.5 12 2" strokeLinejoin="round" />
        </svg>
      )}
    </span>
  );
}

/**
 * Quiet dot + label indicator instead of loud colored pill badges.
 */
export function RepoTypeBadge({ type }: { type: string }) {
  const { t } = useI18n();
  const dotColor =
    type === 'hosted' ? '#10b981' : type === 'proxy' ? '#f59e0b' : '#8b5cf6';
  const label =
    type === 'hosted'
      ? t('common.hosted')
      : type === 'proxy'
        ? t('common.proxy')
        : t('common.group');

  return (
    <span
      className="inline-flex items-center gap-1.5 text-xs font-medium"
      style={{ color: 'var(--text-secondary)' }}
    >
      <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: dotColor }} />
      {label}
    </span>
  );
}

export function AccessBadge({ anonymousRead }: { anonymousRead: boolean }) {
  const { t } = useI18n();
  return (
    <span
      className="inline-flex items-center gap-1.5 rounded border px-1.5 py-0.5 text-[11px] font-medium"
      style={{
        borderColor: 'var(--border-subtle)',
        backgroundColor: 'var(--bg-subtle)',
        color: anonymousRead ? 'var(--text-primary)' : 'var(--text-muted)',
      }}
    >
      <span
        className="h-1.5 w-1.5 rounded-full"
        style={{ backgroundColor: anonymousRead ? '#0ea5e9' : 'var(--text-muted)' }}
      />
      {anonymousRead ? t('common.public') : t('common.private')}
    </span>
  );
}
