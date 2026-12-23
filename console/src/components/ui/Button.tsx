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
    },
    success: {
      cls: 'text-white hover:brightness-110',
      style: { backgroundColor: 'var(--status-success-text)' },
    },
    danger: {
      cls: 'border hover:brightness-95',
      style: {
        backgroundColor: 'var(--status-danger-bg)',
        borderColor: 'var(--status-danger-border)',
        color: 'var(--status-danger-text)',
      },
    },
    secondary: {
      cls: 'border hover:bg-[var(--bg-hover)]',
      style: {
        backgroundColor: 'var(--bg-surface)',
        borderColor: 'var(--border-strong)',
        color: 'var(--text-primary)',
      },
    },
    ghost: {
      cls: 'hover:bg-[var(--bg-hover)]',
      style: { color: 'var(--text-secondary)' },
    },
  };

  const v = variantStyles[variant];
  return (
    <button
      {...rest}
      className={`inline-flex cursor-pointer items-center justify-center gap-1.5 rounded-md font-medium whitespace-nowrap transition-colors disabled:cursor-not-allowed disabled:opacity-55 ${sizeCls} ${v.cls} ${className}`}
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
        className="inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-md border px-2 text-xs font-medium transition-colors hover:bg-[var(--bg-hover)]"
        style={{
          backgroundColor: 'transparent',
          borderColor: 'var(--border-subtle)',
          color: 'var(--text-secondary)',
        }}
      >
        <ThemeIcon className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
        {!compact && <span className="hidden sm:inline">{themeLabel}</span>}
      </button>

      <button
        type="button"
        onClick={toggleLocale}
        title={langTitle}
        aria-label={langTitle}
        className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-md border px-2 text-xs font-medium transition-colors hover:bg-[var(--bg-hover)]"
        style={{
          backgroundColor: 'transparent',
          borderColor: 'var(--border-subtle)',
          color: 'var(--text-secondary)',
        }}
      >
        <Languages className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
        <span>{locale === 'zh-CN' ? 'EN' : '中文'}</span>
      </button>
    </div>
  );
}
