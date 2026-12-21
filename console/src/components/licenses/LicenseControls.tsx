import type { ReactNode } from 'react';
import { useI18n } from '../../lib/i18n';
import { Button } from '../ui/Button';
import { StatusBadge, type StatusTone } from '../ui/StatusBadge';
import type { LicenseOutcome } from './licenseModel';

const tones: Record<LicenseOutcome, StatusTone> = {
  pass: 'success', audit_violation: 'warning', blocked: 'danger', exempted: 'info', unknown: 'neutral',
};

export function LicenseOutcomeBadge({ outcome }: { outcome: LicenseOutcome }) {
  const { t } = useI18n();
  return <StatusBadge tone={tones[outcome]} className="shrink-0 whitespace-nowrap">{t(`license.${outcome}`)}</StatusBadge>;
}

export function LicenseTerms({ terms }: { terms: readonly string[] }) {
  if (!terms.length) return null;
  return (
    <div className="flex min-w-0 flex-wrap gap-1">
      {terms.map((term) => <code key={term} className="max-w-full rounded border border-[var(--border-strong)] bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[11px] leading-4 text-[var(--text-secondary)] [overflow-wrap:anywhere]">{term}</code>)}
    </div>
  );
}

export function LicenseSegments<T extends string>({ label, value, options, onChange, disabled }: {
  label: string;
  value: T;
  options: readonly { value: T; label: ReactNode }[];
  onChange: (value: T) => void;
  disabled?: boolean;
}) {
  return (
    <div role="group" aria-label={label} className="inline-flex flex-wrap gap-1 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-subtle)] p-1">
      {options.map((option) => (
        <Button key={option.value} type="button" variant="ghost" size="sm" aria-pressed={option.value === value}
          disabled={disabled} onClick={() => onChange(option.value)}
          className={`h-auto min-h-7 flex-none touch-manipulation whitespace-nowrap px-2.5 py-1 leading-tight focus-visible:outline-2 focus-visible:outline-[var(--accent)] ${option.value === value ? 'bg-[var(--accent-soft)]' : ''}`}
          style={{ color: option.value === value ? 'var(--accent-text)' : 'var(--text-secondary)' }}>
          {option.label}
        </Button>
      ))}
    </div>
  );
}
