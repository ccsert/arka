import type { ButtonHTMLAttributes, ReactNode } from 'react';
import { Languages, Monitor, Moon, Sun } from 'lucide-react';
import { useI18n } from '../../lib/i18n';
import { useTheme, type ThemeMode } from '../../lib/theme';

type ButtonVariant = 'primary' | 'secondary' | 'emerald' | 'danger' | 'ghost';

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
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
  const sizeCls = size === 'sm' ? 'h-8 px-2.5 text-xs' : 'h-9 px-3.5 text-xs';

  const variantStyles: Record<ButtonVariant, { cls: string; style?: React.CSSProperties }> = {
    primary: {
      cls: 'bg-blue-600 text-white hover:bg-blue-500 shadow-xs',
    },
    emerald: {
      cls: 'bg-emerald-600 text-white hover:bg-emerald-500 shadow-xs',
    },
    danger: {
      cls: 'border border-rose-500/35 bg-rose-500/12 text-rose-600 dark:text-rose-400 hover:bg-rose-500/20',
    },
    secondary: {
      cls: 'border hover:opacity-90',
      style: {
        backgroundColor: 'var(--bg-surface)',
        borderColor: 'var(--border-strong)',
        color: 'var(--text-primary)',
        boxShadow: 'var(--shadow-sm)',
      },
    },
    ghost: {
      cls: 'hover:bg-blue-500/10',
      style: { color: 'var(--text-secondary)' },
    },
  };

  const v = variantStyles[variant];
  return (
    <button
      {...rest}
      className={`inline-flex cursor-pointer items-center justify-center gap-1.5 rounded-lg font-medium transition-all disabled:cursor-not-allowed disabled:opacity-50 ${sizeCls} ${v.cls} ${className}`}
      style={{ ...v.style, ...rest.style }}
    >
      {children}
    </button>
  );
}

export function ThemeLangControls({ compact = false }: { compact?: boolean }) {
  const { mode, setMode } = useTheme();
  const { locale, toggleLocale, t } = useI18n();

  const cycleTheme = () => {
    const order: ThemeMode[] = ['light', 'dark', 'system'];
    const idx = order.indexOf(mode);
    const next = order[(idx + 1) % order.length] ?? 'light';
    setMode(next);
  };

  const ThemeIcon = mode === 'light' ? Sun : mode === 'dark' ? Moon : Monitor;
  const themeLabel =
    mode === 'light' ? t('theme.light') : mode === 'dark' ? t('theme.dark') : t('theme.system');

  return (
    <div className="flex items-center gap-1.5">
      <button
        type="button"
        onClick={cycleTheme}
        title={themeLabel}
        className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border px-2 text-xs font-medium transition-colors hover:opacity-85"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: 'var(--border-default)',
          color: 'var(--text-secondary)',
        }}
      >
        <ThemeIcon className="h-3.5 w-3.5 text-amber-500" />
        {!compact && <span>{themeLabel}</span>}
      </button>

      <button
        type="button"
        onClick={toggleLocale}
        title={locale === 'zh-CN' ? 'Switch to English' : '切换为简体中文'}
        className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border px-2 text-xs font-medium transition-colors hover:opacity-85"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: 'var(--border-default)',
          color: 'var(--text-secondary)',
        }}
      >
        <Languages className="h-3.5 w-3.5 text-blue-500" />
        <span>{locale === 'zh-CN' ? 'EN' : '中文'}</span>
      </button>
    </div>
  );
}
