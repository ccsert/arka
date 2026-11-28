import { useState, type FormEvent } from 'react';
import { Plus, Trash2 } from 'lucide-react';
import type { LicenseExemptionInput } from '../../client/types.gen';
import { useI18n } from '../../lib/i18n';
import { Button } from '../ui/Button';
import { TextInput } from '../ui/Input';
import { Modal } from '../ui/Modal';
import { StatusBadge } from '../ui/StatusBadge';
import { LicenseTerms } from './LicenseControls';
import { exemptionInput, isActiveExemption } from './licenseModel';

const blankRule: LicenseExemptionInput = { reason: '', expiresAt: '' };

export function LicenseExemptions({ rules, onChange, readOnly, disabled }: {
  rules: LicenseExemptionInput[];
  onChange: (rules: LicenseExemptionInput[]) => void;
  readOnly: boolean;
  disabled: boolean;
}) {
  const { t, locale } = useI18n();
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState(blankRule);
  const [error, setError] = useState<'requiredExemption' | 'invalidPurl'>();
  const now = Date.now();
  const date = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' });

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const result = exemptionInput(draft);
    if (result.error) {
      setError(result.error);
      return;
    }
    onChange([...rules, result.rule]);
    setOpen(false);
  }

  return (
    <div className="space-y-2 border-t border-[var(--border-subtle)] pt-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 className="text-xs font-semibold text-[var(--text-primary)]">{t('license.exemptions')}</h4>
        {!readOnly && <Button size="sm" variant="secondary" disabled={disabled || rules.length >= 200} type="button"
          onClick={() => { setDraft(blankRule); setError(undefined); setOpen(true); }}>
          <Plus className="size-3.5" />{t('license.addExemption')}
        </Button>}
      </div>
      {rules.length === 0 ? <p className="text-xs text-[var(--text-secondary)]">{t('license.noExemptions')}</p> : (
        <ul className="divide-y divide-[var(--border-subtle)] rounded-md border border-[var(--border-subtle)] bg-[var(--bg-subtle)]">
          {rules.map((rule, index) => {
            const active = isActiveExemption(rule, now);
            const selectors = [
              [t('license.package'), rule.packageName], [t('license.purl'), rule.purl], [t('license.path'), rule.assetPath],
            ] as const;
            return (
              <li key={`${index}-${rule.reason}-${rule.expiresAt}`} className="grid min-w-0 gap-1 px-2.5 py-2">
                <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <StatusBadge tone={active ? 'success' : 'neutral'}>{t(active ? 'license.active' : 'license.expired')}</StatusBadge>
                  <span className="tabular-nums text-[11px] text-[var(--text-secondary)]">
                    {t('license.expiresAt', { time: date.format(new Date(rule.expiresAt)) })}
                  </span>
                  {!readOnly && <Button type="button" size="sm" variant="ghost" className="ml-auto px-1.5" disabled={disabled}
                    aria-label={t('license.removeExemption', { rule: rule.reason })} onClick={() => onChange(rules.filter((_, i) => i !== index))}>
                    <Trash2 className="size-3.5" />
                  </Button>}
                </div>
                <p className="text-xs font-medium text-[var(--text-primary)] [overflow-wrap:anywhere]">{rule.reason}</p>
                <dl className="flex flex-wrap gap-x-3 gap-y-1 text-[11px]">
                  {selectors.filter(([, value]) => value).map(([label, value]) => <div key={label} className="min-w-0">
                    <dt className="mr-1 inline text-[var(--text-secondary)]">{label}</dt>
                    <dd className="inline font-mono text-[var(--text-primary)] [overflow-wrap:anywhere]">{value}</dd>
                  </div>)}
                </dl>
                {rule.licenseExpression && <LicenseTerms terms={[rule.licenseExpression]} />}
              </li>
            );
          })}
        </ul>
      )}

      <Modal open={open} onOpenChange={setOpen} title={t('license.addExemption')} description={t('license.requiredExemption')}>
        <form onSubmit={submit} className="space-y-3">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <TextInput label={t('license.package')} value={draft.packageName ?? ''} inputClassName="max-sm:text-base" maxLength={1024} onChange={(packageName) => setDraft({ ...draft, packageName })} />
            <TextInput label={t('license.purl')} value={draft.purl ?? ''} inputClassName="max-sm:text-base" maxLength={4096} onChange={(purl) => setDraft({ ...draft, purl })} />
            <TextInput label={t('license.path')} value={draft.assetPath ?? ''} inputClassName="max-sm:text-base" maxLength={4096} onChange={(assetPath) => setDraft({ ...draft, assetPath })} />
            <TextInput label={t('license.expression')} value={draft.licenseExpression ?? ''} inputClassName="max-sm:text-base" maxLength={4096} onChange={(licenseExpression) => setDraft({ ...draft, licenseExpression })} />
          </div>
          <TextInput label={t('license.reason')} required value={draft.reason} maxLength={2048} inputClassName="max-sm:text-base" onChange={(reason) => setDraft({ ...draft, reason })} />
          <TextInput label={t('license.expires')} type="datetime-local" required value={draft.expiresAt} inputClassName="max-sm:text-base" onChange={(expiresAt) => setDraft({ ...draft, expiresAt })} />
          {error && <p role="alert" className="text-xs text-[var(--status-danger-text)]">{t(`license.${error}`)}</p>}
          <div className="flex flex-wrap justify-end gap-2">
            <Button type="button" variant="secondary" onClick={() => setOpen(false)}>{t('common.cancel')}</Button>
            <Button type="submit">{t('license.addExemption')}</Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
