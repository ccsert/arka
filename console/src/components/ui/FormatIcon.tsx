import { CloudDownload, Globe, HardDrive, Layers, Lock } from 'lucide-react';
import { useI18n } from '../../lib/i18n';

interface FormatStyle {
  bg: string;
  text: string;
  border: string;
  accentHex: string;
}

const FORMAT_STYLES: Record<string, FormatStyle> = {
  maven: {
    bg: 'bg-orange-500/12',
    text: 'text-orange-600 dark:text-orange-400',
    border: 'border-orange-500/25',
    accentHex: '#ea580c',
  },
  npm: {
    bg: 'bg-rose-500/12',
    text: 'text-rose-600 dark:text-rose-400',
    border: 'border-rose-500/25',
    accentHex: '#e11d48',
  },
  pypi: {
    bg: 'bg-amber-500/12',
    text: 'text-amber-600 dark:text-amber-400',
    border: 'border-amber-500/25',
    accentHex: '#d97706',
  },
  oci: {
    bg: 'bg-sky-500/12',
    text: 'text-sky-600 dark:text-sky-400',
    border: 'border-sky-500/25',
    accentHex: '#0284c7',
  },
  raw: {
    bg: 'bg-emerald-500/12',
    text: 'text-emerald-600 dark:text-emerald-400',
    border: 'border-emerald-500/25',
    accentHex: '#059669',
  },
};

const DEFAULT_STYLE: FormatStyle = {
  bg: 'bg-violet-500/12',
  text: 'text-violet-600 dark:text-violet-400',
  border: 'border-violet-500/25',
  accentHex: '#7c3aed',
};

export function getFormatStyle(format: string): FormatStyle {
  return FORMAT_STYLES[format.toLowerCase()] ?? DEFAULT_STYLE;
}

export function FormatIcon({
  format,
  size = 'md',
}: {
  format: string;
  size?: 'sm' | 'md' | 'lg';
}) {
  const key = format.toLowerCase();
  const style = getFormatStyle(key);
  const boxCls =
    size === 'sm'
      ? 'h-6 w-6 rounded-md'
      : size === 'lg'
        ? 'h-11 w-11 rounded-xl'
        : 'h-8 w-8 rounded-lg';
  const svgCls = size === 'sm' ? 'h-3.5 w-3.5' : size === 'lg' ? 'h-6 w-6' : 'h-4.5 w-4.5';

  return (
    <span
      className={`inline-flex shrink-0 items-center justify-center border ${boxCls} ${style.bg} ${style.border}`}
      style={{ color: style.accentHex }}
    >
      {key === 'maven' && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls} stroke="currentColor" strokeWidth="2">
          <path d="M20.24 12.24a6 6 0 0 0-8.49-8.49L5 10.5V19h8.5z" strokeLinecap="round" strokeLinejoin="round" />
          <line x1="16" y1="8" x2="2" y2="22" strokeLinecap="round" />
          <line x1="17.5" y1="15" x2="9" y2="15" strokeLinecap="round" />
        </svg>
      )}
      {key === 'npm' && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls} stroke="currentColor" strokeWidth="2">
          <rect x="3" y="5" width="18" height="14" rx="2" />
          <path d="M7 15V9h3v6M13 15V9h4v4h-4" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      )}
      {key === 'pypi' && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls}>
          <path
            d="M12 3c-3.2 0-3 1.4-3 1.4V6.5h3.1v.8H7.5S5 7 5 10.6s2.1 3.4 2.1 3.4h1.3v-1.7s-.1-2.1 2.1-2.1h3.6s2 .03 2-1.9V5.1S16.4 3 12 3Z"
            fill="#2563eb"
          />
          <circle cx="10.2" cy="5.2" r="0.8" fill="#ffffff" />
          <path
            d="M12 21c3.2 0 3-1.4 3-1.4v-2.1h-3.1v-.8h4.6s2.5.3 2.5-3.3-2.1-3.4-2.1-3.4h-1.3v1.7s.1 2.1-2.1 2.1H9.9s-2-.03-2 1.9v3.2S7.6 21 12 21Z"
            fill="#f59e0b"
          />
          <circle cx="13.8" cy="18.8" r="0.8" fill="#ffffff" />
        </svg>
      )}
      {key === 'oci' && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls} stroke="currentColor" strokeWidth="1.9">
          <rect x="3" y="9" width="4" height="4" rx="0.6" />
          <rect x="8.5" y="9" width="4" height="4" rx="0.6" />
          <rect x="14" y="9" width="4" height="4" rx="0.6" />
          <rect x="8.5" y="4" width="4" height="4" rx="0.6" />
          <path d="M2 14.5h18.5c1 0 1.5.7 1.2 1.7-.7 2.5-3.1 4.3-6.7 4.3H8.5c-3.8 0-6.5-2.2-6.5-6Z" strokeLinejoin="round" />
        </svg>
      )}
      {key === 'raw' && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls} stroke="currentColor" strokeWidth="2">
          <path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z" strokeLinejoin="round" />
          <path d="m3.3 7 8.7 5 8.7-5M12 22V12" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      )}
      {!FORMAT_STYLES[key] && (
        <svg viewBox="0 0 24 24" fill="none" className={svgCls} stroke="currentColor" strokeWidth="2">
          <polygon points="12 2 22 8.5 22 15.5 12 22 2 15.5 2 8.5 12 2" strokeLinejoin="round" />
        </svg>
      )}
    </span>
  );
}

export function RepoTypeBadge({ type }: { type: string }) {
  const { t } = useI18n();
  if (type === 'hosted') {
    return (
      <span
        className="inline-flex items-center gap-1 rounded-full border border-emerald-500/25 bg-emerald-500/12 px-2.5 py-0.5 text-[11px] font-medium"
        style={{ color: '#059669' }}
      >
        <HardDrive className="h-3 w-3" />
        {t('common.hosted')}
      </span>
    );
  }
  if (type === 'proxy') {
    return (
      <span
        className="inline-flex items-center gap-1 rounded-full border border-amber-500/25 bg-amber-500/12 px-2.5 py-0.5 text-[11px] font-medium"
        style={{ color: '#d97706' }}
      >
        <CloudDownload className="h-3 w-3" />
        {t('common.proxy')}
      </span>
    );
  }
  return (
    <span
      className="inline-flex items-center gap-1 rounded-full border border-violet-500/25 bg-violet-500/12 px-2.5 py-0.5 text-[11px] font-medium"
      style={{ color: '#7c3aed' }}
    >
      <Layers className="h-3 w-3" />
      {t('common.group')}
    </span>
  );
}

export function AccessBadge({ anonymousRead }: { anonymousRead: boolean }) {
  const { t } = useI18n();
  if (anonymousRead) {
    return (
      <span
        className="inline-flex items-center gap-1 rounded-full border border-sky-500/25 bg-sky-500/12 px-2.5 py-0.5 text-[11px] font-medium"
        style={{ color: '#0284c7' }}
      >
        <Globe className="h-3 w-3" />
        {t('common.public')}
      </span>
    );
  }
  return (
    <span
      className="inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-[11px] font-medium"
      style={{
        borderColor: 'var(--border-strong)',
        backgroundColor: 'var(--bg-subtle)',
        color: 'var(--text-muted)',
      }}
    >
      <Lock className="h-3 w-3" />
      {t('common.private')}
    </span>
  );
}
