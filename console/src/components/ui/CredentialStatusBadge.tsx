import { Lock, LockOpen } from 'lucide-react';
import { useI18n } from '../../lib/i18n';

export interface CredentialStatusBadgeProps {
  configured: boolean;
  label?: string;
  unconfiguredLabel?: string;
  showWhenUnconfigured?: boolean;
  size?: 'xs' | 'sm';
  title?: string;
  className?: string;
}

/**
 * Precision Vault unified encrypted credential status badge.
 * Displays a crisp lock glyph with semantic emerald/neutral styling across Light & Dark themes.
 */
export function CredentialStatusBadge({
  configured,
  label,
  unconfiguredLabel,
  showWhenUnconfigured = true,
  size = 'sm',
  title,
  className = '',
}: CredentialStatusBadgeProps) {
  const { t } = useI18n();

  if (!configured && !showWhenUnconfigured) {
    return null;
  }

  const text = configured
    ? (label ?? t('cred.encryptedSaved'))
    : (unconfiguredLabel ?? t('cred.unconfigured'));

  const sizeCls =
    size === 'xs'
      ? 'gap-1 px-1.5 py-0.25 text-[10px]'
      : 'gap-1 px-1.5 py-0.5 text-[11px]';

  const iconCls = size === 'xs' ? 'h-2.5 w-2.5 shrink-0' : 'h-3 w-3 shrink-0';

  return (
    <span
      title={title ?? text}
      className={`inline-flex items-center whitespace-nowrap rounded border font-medium ${sizeCls} ${className}`}
      style={
        configured
          ? {
              backgroundColor: 'var(--status-success-bg)',
              borderColor: 'var(--status-success-border)',
              color: 'var(--status-success-text)',
            }
          : {
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-muted)',
            }
      }
    >
      {configured ? (
        <Lock className={iconCls} aria-hidden="true" />
      ) : (
        <LockOpen className={iconCls} aria-hidden="true" />
      )}
      <span>{text}</span>
    </span>
  );
}
