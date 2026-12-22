import { Plus, Trash2 } from 'lucide-react';
import type { RetentionRule } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { TextInput } from '../../components/ui/Input';
import { NumberInput } from '../../components/ui/NumberInput';
import { useI18n } from '../../lib/i18n';

export function emptyRetentionRule(rule: RetentionRule) {
  return !rule.pathPrefix?.trim() && !rule.includeRegex?.trim() && !rule.maxAgeDays && !rule.idleDays && !rule.minSizeBytes;
}

export function RetentionRuleGroups({ rules, onChange, idleSupported }: {
  rules: RetentionRule[];
  onChange: (rules: RetentionRule[]) => void;
  idleSupported: boolean;
}) {
  const { t } = useI18n();
  const change = (index: number, patch: Partial<RetentionRule>) =>
    onChange(rules.map((rule, i) => i === index ? { ...rule, ...patch } : rule));
  return <section aria-label={t('retention.ruleGroups')} className="space-y-2.5">
    {rules.map((rule, i) => <fieldset key={i} className="space-y-2 rounded-md border border-[var(--border-subtle)] p-3">
      <legend className="px-1.5 text-xs font-semibold">{t('retention.ruleGroupNumber', { n: i + 2 })}</legend>
      <div className="flex items-center justify-between gap-2 text-xs">
        <p className="text-[var(--text-muted)]">{t('retention.groupAll')}</p>
        <Button type="button" size="sm" variant="ghost" onClick={() => onChange(rules.filter((_, index) => i !== index))}>
          <Trash2 size={13} />{t('retention.removeGroup')}
        </Button>
      </div>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <TextInput label={t('repoDetail.pathPrefix')} value={rule.pathPrefix ?? ''} onChange={(pathPrefix) => change(i, { pathPrefix })} maxLength={1024} />
        <TextInput label={t('repoDetail.includeRegex')} value={rule.includeRegex ?? ''} onChange={(includeRegex) => change(i, { includeRegex })} maxLength={1024} />
        <NumberInput label={t('repoDetail.maxAge')} min={0} max={3650} unit="d" value={rule.maxAgeDays ?? 0} onChange={(maxAgeDays) => change(i, { maxAgeDays })} />
        <NumberInput label={t('repoDetail.minSizeBytes')} min={0} max={10737418240} unit="B" value={rule.minSizeBytes ?? 0} onChange={(minSizeBytes) => change(i, { minSizeBytes })} />
        {idleSupported && <NumberInput label={t('retention.idleDays')} min={0} max={3650} unit="d" value={rule.idleDays ?? 0} onChange={(idleDays) => change(i, { idleDays })} />}
      </div>
      {emptyRetentionRule(rule) && <p role="status" className="text-xs text-[var(--text-muted)]">{t('retention.emptyGroup')}</p>}
    </fieldset>)}
    <div className="flex flex-wrap items-center gap-2 text-xs">
      <Button type="button" size="sm" variant="secondary" disabled={rules.length >= 8} onClick={() => onChange([...rules, {}])}>
        <Plus size={13} />{t('retention.addGroup')}
      </Button>
      {rules.length > 0 && <p className="text-[var(--text-muted)]">{t('retention.combinedSemantics')}</p>}
    </div>
    {rules.length > 0 && <p className="text-xs text-[var(--text-muted)]">{t(idleSupported ? 'retention.idleNotice' : 'retention.idleNotSupported')}</p>}
  </section>;
}
