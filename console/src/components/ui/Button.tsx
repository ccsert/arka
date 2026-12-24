import type { ButtonHTMLAttributes, MouseEvent, ReactNode, Ref } from 'react';
import { Languages, Monitor, Moon, Sun } from 'lucide-react';
import { useI18n } from '../../lib/i18n';
import { useTheme, type ThemeMode } from '../../lib/theme';

type ButtonVariant = 'primary' | 'secondary' | 'success' | 'danger' | 'ghost';

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  ref?: Ref<HTMLButtonElement>;
  variant?: ButtonVariant;
  size?: 'sm' | 'md';
  children: ReactNode;
}

export function Button({
  variant = 'primary',
  size = 'md',
  className = '',
  children,
  ...rest
}: ButtonProps) {
  const sizeCls = size === 'sm' ? 'h-7 px-2.5 text-xs' : 'h-8 px-3 text-[13px]';

  const variantStyles: Record<ButtonVariant, { cls: string; style?: React.CSSProperties }> = {
    primary: {
      cls: 'text-white bg-[var(--accent-btn)] hover:bg-[var(--accent-btn-hover)]',
      style: { boxShadow: 'var(--shadow-btn-primary)' },
    },
    success: {
      cls: 'text-white bg-[var(--status-success-btn)] hover:bg-[var(--status-success-btn-hover)]',
      style: { boxShadow: 'var(--shadow-btn-primary)' },
    },
    danger: {
      cls: 'border bg-[var(--status-danger-bg)] border-[var(--status-danger-border)] text-[var(--status-danger-text)] hover:bg-[var(--status-danger-hover-bg)] hover:border-[var(--status-danger-hover-border)]',
    },
    secondary: {
      cls: 'border bg-[var(--bg-surface)] border-[var(--border-strong)] text-[var(--text-primary)] hover:bg-[var(--bg-hover)] hover:border-[var(--border-hover)]',
      style: { boxShadow: 'var(--shadow-btn-secondary)' },
    },
    ghost: {
      cls: 'text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]',
    },
  };

  const v = variantStyles[variant];
  return (
    <button
      {...rest}
      className={`inline-flex cursor-pointer items-center justify-center gap-1.5 rounded-md font-medium whitespace-nowrap transition-[background-color,border-color,color,box-shadow,transform] duration-100 active:scale-[0.985] disabled:cursor-not-allowed disabled:opacity-55 disabled:active:scale-100 ${sizeCls} ${v.cls} ${className}`}
      style={{ ...v.style, ...rest.style }}
    >
      {children}
    </button>
  );
}

export function ThemeLangControls({ compact = false }: { compact?: boolean }) {
  const { mode, setMode } = useTheme();
  const { locale, toggleLocale, t } = useI18n();

  const cycleTheme = (event: MouseEvent<HTMLButtonElement>) => {
    const order: ThemeMode[] = ['light', 'dark', 'system'];
    const next = order[(order.indexOf(mode) + 1) % order.length] ?? 'light';
    setMode(next, event);
  };

  const ThemeIcon = mode === 'light' ? Sun : mode === 'dark' ? Moon : Monitor;
  const themeLabel =
    mode === 'light' ? t('theme.light') : mode === 'dark' ? t('theme.dark') : t('theme.system');
  const langTitle = locale === 'zh-CN' ? 'Switch to English' : '切换为简体中文';

  return (
    <div className="flex items-center gap-1">
      <button
        type="button"
        data-testid="theme-toggle"
        data-theme-mode={mode}
        onClick={cycleTheme}
        title={themeLabel}
        aria-label={themeLabel}
        className="inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-md border border-[var(--border-subtle)] bg-transparent px-2 text-xs font-medium text-[var(--text-secondary)] transition-[background-color,border-color,color,transform] duration-100 hover:border-[var(--border-strong)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] active:scale-[0.98]"
      >
        <ThemeIcon className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
        {!compact && <span className="hidden sm:inline">{themeLabel}</span>}
      </button>

      <button
        type="button"
        onClick={toggleLocale}
        title={langTitle}
        aria-label={langTitle}
        className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-transparent px-2 text-xs font-medium text-[var(--text-secondary)] transition-[background-color,border-color,color,transform] duration-100 hover:border-[var(--border-strong)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] active:scale-[0.98]"
      >
        <Languages className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
        <span>{locale === 'zh-CN' ? 'EN' : '中文'}</span>
      </button>
    </div>
  );
}
