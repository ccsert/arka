import { useId } from 'react';
import { Lock, Pencil, ShieldCheck } from 'lucide-react';
import { useI18n } from '../../lib/i18n';
import type { WritePolicy } from '../../lib/m1Payloads';

/**
 * Semantic badge for hosted repository write policies.
 * By default hides the standard 'allow' policy to keep tables & headers uncluttered.
 */
export function WritePolicyBadge({
  policy,
  showDefault = false,
  className = '',
}: {
  policy: WritePolicy;
  showDefault?: boolean;
  className?: string;
}) {
  const { t } = useI18n();

  if (policy === 'allow' && !showDefault) {
    return null;
  }

  if (policy === 'deny') {
    return (
      <span
        title={t('writePolicy.denyDesc')}
        className={`inline-flex items-center gap-1 whitespace-nowrap rounded border px-1.5 py-0.5 text-[11px] font-medium ${className}`}
        style={{
          backgroundColor: 'var(--status-warning-bg)',
          borderColor: 'var(--status-warning-border)',
          color: 'var(--status-warning-text)',
        }}
      >
        <Lock className="h-3 w-3 shrink-0" aria-hidden="true" />
        <span>{t('writePolicy.badgeDeny')}</span>
      </span>
    );
  }

  if (policy === 'allow_once') {
    return (
      <span
        title={t('writePolicy.allowOnceDesc')}
        className={`inline-flex items-center gap-1 whitespace-nowrap rounded border px-1.5 py-0.5 text-[11px] font-medium ${className}`}
        style={{
          backgroundColor: 'var(--status-info-bg)',
          borderColor: 'var(--status-info-border)',
          color: 'var(--status-info-text)',
        }}
      >
        <ShieldCheck className="h-3 w-3 shrink-0" aria-hidden="true" />
        <span>{t('writePolicy.badgeAllowOnce')}</span>
      </span>
    );
  }

  return (
    <span
      title={t('writePolicy.allowDesc')}
      className={`inline-flex items-center gap-1 whitespace-nowrap rounded border px-1.5 py-0.5 text-[11px] font-medium ${className}`}
      style={{
        backgroundColor: 'var(--bg-subtle)',
        borderColor: 'var(--border-subtle)',
        color: 'var(--text-secondary)',
      }}
    >
      <Pencil className="h-3 w-3 shrink-0" aria-hidden="true" />
      <span>{t('writePolicy.badgeAllow')}</span>
    </span>
  );
}

/**
 * Precision Vault 3-option segmented card radio selector for Hosted Repository writePolicy.
 */
export function WritePolicySelector({
  value,
  onChange,
  disabled = false,
  label,
}: {
  value: WritePolicy;
  onChange: (policy: WritePolicy) => void;
  disabled?: boolean;
  label?: string;
}) {
  const { t } = useI18n();
  const groupLabelId = useId();

  const options: {
    value: WritePolicy;
    title: string;
    badge?: string;
    desc: string;
    icon: typeof Pencil;
    tone: 'accent' | 'info' | 'warning';
  }[] = [
    {
      value: 'allow',
      title: t('writePolicy.allowTitle'),
      desc: t('writePolicy.allowDesc'),
      icon: Pencil,
      tone: 'accent',
    },
    {
      value: 'allow_once',
      title: t('writePolicy.allowOnceTitle'),
      badge: t('writePolicy.recommendedBadge'),
      desc: t('writePolicy.allowOnceDesc'),
      icon: ShieldCheck,
      tone: 'info',
    },
    {
      value: 'deny',
      title: t('writePolicy.denyTitle'),
      desc: t('writePolicy.denyDesc'),
      icon: Lock,
      tone: 'warning',
    },
  ];

  return (
    <div>
      {label !== '' && (
        <div
          id={groupLabelId}
          className="mb-1.5 text-xs font-medium"
          style={{ color: 'var(--text-secondary)' }}
        >
          {label ?? t('writePolicy.fieldLabel')}
        </div>
      )}
      <div
        role="radiogroup"
        aria-labelledby={label !== '' ? groupLabelId : undefined}
        className="grid grid-cols-1 gap-2"
      >
        {options.map((opt) => {
          const selected = value === opt.value;
          const Icon = opt.icon;
          const activeBorder =
            opt.tone === 'warning' ? 'var(--status-warning-base)' : 'var(--accent)';
          const activeBg =
            opt.tone === 'warning' ? 'var(--status-warning-bg)' : 'var(--accent-soft)';
          const activeIconColor =
            opt.tone === 'warning' ? 'var(--status-warning-text)' : 'var(--accent-text)';

          return (
            <button
              key={opt.value}
              type="button"
              role="radio"
              aria-checked={selected}
              disabled={disabled}
              onClick={() => onChange(opt.value)}
              className="flex w-full cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors disabled:cursor-not-allowed disabled:opacity-55"
              style={{
                borderColor: selected ? activeBorder : 'var(--border-subtle)',
                backgroundColor: selected ? activeBg : 'var(--bg-surface)',
              }}
            >
              <span
                className="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-md border"
                style={{
                  borderColor: selected ? activeBorder : 'var(--border-subtle)',
                  backgroundColor: 'var(--bg-surface)',
                  color: selected ? activeIconColor : 'var(--text-muted)',
                }}
              >
                <Icon className="h-3.5 w-3.5" aria-hidden="true" />
              </span>
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-1.5">
                  <span
                    className="text-xs font-semibold"
                    style={{ color: 'var(--text-primary)' }}
                  >
                    {opt.title}
                  </span>
                  <span
                    className="rounded border px-1 py-0.25 font-mono text-[10px]"
                    style={{
                      borderColor: 'var(--border-subtle)',
                      backgroundColor: 'var(--bg-subtle)',
                      color: 'var(--text-muted)',
                    }}
                  >
                    {opt.value}
                  </span>
                  {opt.badge && (
                    <span
                      className="rounded border px-1.5 py-0.25 text-[10px] font-medium"
                      style={{
                        backgroundColor: 'var(--status-info-bg)',
                        borderColor: 'var(--status-info-border)',
                        color: 'var(--status-info-text)',
                      }}
                    >
                      {opt.badge}
                    </span>
                  )}
                </div>
                <p
                  className="mt-0.5 text-[11px] leading-relaxed"
                  style={{ color: 'var(--text-muted)' }}
                >
                  {opt.desc}
                </p>
              </div>
              <span
                className="mt-1 flex h-4 w-4 shrink-0 items-center justify-center rounded-full border"
                style={{
                  borderColor: selected ? activeBorder : 'var(--border-strong)',
                  backgroundColor: 'var(--bg-surface)',
                }}
                aria-hidden="true"
              >
                {selected && (
                  <span
                    className="h-2 w-2 rounded-full"
                    style={{ backgroundColor: activeBorder }}
                  />
                )}
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}
