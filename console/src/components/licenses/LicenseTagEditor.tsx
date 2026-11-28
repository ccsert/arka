import { useState } from 'react';
import { Plus, X } from 'lucide-react';
import { useI18n } from '../../lib/i18n';
import { Button } from '../ui/Button';
import { TextInput } from '../ui/Input';
import { LicenseTerms } from './LicenseControls';
import { addLicenseTerm, licensePresets, type LicenseList } from './licenseModel';

export function LicenseTagEditor({ list, values, onChange, readOnly, disabled }: {
  list: LicenseList;
  values: string[];
  onChange: (values: string[]) => void;
  readOnly: boolean;
  disabled: boolean;
}) {
  const { t } = useI18n();
  const [draft, setDraft] = useState('');
  const [error, setError] = useState<'invalidTerm' | 'duplicateTerm' | 'limit'>();
  const label = t(`license.${list}`);

  function add(raw: string, manual = false) {
    const result = addLicenseTerm(values, raw);
    if (result.error) {
      setError(result.error);
      return;
    }
    onChange(result.entries);
    setError(undefined);
    if (manual) setDraft('');
  }

  return (
    <div className="min-w-0 space-y-1.5">
      <h4 className="text-xs font-semibold text-[var(--text-primary)]">{label}</h4>
      {readOnly ? <LicenseTerms terms={values} /> : (
        <>
          {!!values.length && <ul className="flex flex-wrap gap-1.5" aria-label={label}>
            {values.map((term) => (
              <li key={term} className="inline-flex max-w-full items-center gap-1 rounded-md border border-[var(--border-strong)] bg-[var(--bg-subtle)] pl-2 text-[var(--text-primary)]">
                <code className="min-w-0 py-1 text-[11px] leading-4 [overflow-wrap:anywhere]">{term}</code>
                <Button size="sm" variant="ghost" type="button" disabled={disabled} className="h-7 shrink-0 px-1.5 focus-visible:outline-2 focus-visible:outline-[var(--accent)]"
                  aria-label={t('license.removeTerm', { term })} onClick={() => { onChange(values.filter((value) => value !== term)); setError(undefined); }}>
                  <X className="size-3" />
                </Button>
              </li>
            ))}
          </ul>}
          <div className="flex items-start gap-1.5">
            <TextInput value={draft} onChange={(value) => { setDraft(value); setError(undefined); }} className="min-w-0 flex-1"
              inputLabel={t('license.termLabel', { list: label })} placeholder={t('license.termPlaceholder')}
              maxLength={4096} inputClassName="max-sm:text-base placeholder:text-[var(--text-secondary)] placeholder:opacity-100" disabled={disabled}
              onKeyDown={(event) => { if (event.key === 'Enter' && !event.nativeEvent.isComposing) { event.preventDefault(); if (draft.trim()) add(draft, true); } }} />
            <Button variant="secondary" type="button" disabled={disabled || !draft.trim()}
              aria-label={t('license.addTerm')} title={t('license.enterHint')} onClick={() => add(draft, true)}>
              <Plus className="size-4" />
            </Button>
          </div>
          <div className="flex flex-wrap gap-1.5">
            {licensePresets[list].map((term) => {
              const selected = values.some((value) => value.toLowerCase() === term.toLowerCase());
              return (
                <Button key={term} type="button" variant="secondary" size="sm" className="h-7 gap-1 px-1.5 font-mono text-[10px] focus-visible:outline-2 focus-visible:outline-[var(--accent)]"
                  aria-label={t('license.preset', { term, list: label })} disabled={selected || disabled} onClick={() => add(term)}>
                  <Plus className="size-3" />{term}
                </Button>
              );
            })}
          </div>
        </>
      )}
      {error && <p role="alert" className="text-xs text-[var(--status-danger-text)]">{t(`license.${error}`)}</p>}
      {list === 'allow' && <p className="text-xs leading-relaxed text-[var(--text-secondary)]">{t('license.allowHint')}</p>}
    </div>
  );
}
