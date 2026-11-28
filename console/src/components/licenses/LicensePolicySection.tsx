import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { CircleAlert, ShieldCheck } from 'lucide-react';
import { useState } from 'react';
import { getRepositorySecurityPolicy, updateRepositoryLicensePolicy } from '../../client/sdk.gen';
import type { LicensePolicyInput } from '../../client/types.gen';
import { unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { Button } from '../ui/Button';
import { AppSwitch } from '../ui/Switch';
import { useToast } from '../ui/Toast';
import { LicenseCompliancePanel } from './LicenseCompliancePanel';
import { LicenseSegments } from './LicenseControls';
import { LicenseExemptions } from './LicenseExemptions';
import { LicenseTagEditor } from './LicenseTagEditor';
import { isActiveExemption, licenseChanges, licenseDraft, licenseModes, type LicenseDraft, type LicenseMode } from './licenseModel';

export function LicensePolicySection({ repoId, canEdit }: { repoId: string; canEdit: boolean }) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const [draft, setDraft] = useState<{ baseline: LicenseDraft; value: LicenseDraft }>();
  const policyKey = ['repository', repoId, 'security', 'policy'] as const;
  const policy = useQuery({
    queryKey: policyKey,
    retry: false,
    queryFn: async () => unwrap(await getRepositorySecurityPolicy({ path: { id: repoId } })),
  });
  const saved = policy.data ? licenseDraft(policy.data) : undefined;
  const activeExemptions = saved?.licenseExemptions.filter((rule) => isActiveExemption(rule, Date.now())).length;
  const form = draft?.value ?? saved;
  const changes = draft ? licenseChanges(draft.baseline, draft.value) : {};
  const dirty = Object.keys(changes).length > 0;
  const save = useMutation({
    mutationFn: async (body: LicensePolicyInput) => unwrap(await updateRepositoryLicensePolicy({ path: { id: repoId }, body })),
    onSuccess: (value) => {
      qc.setQueryData(policyKey, value);
      setDraft(undefined);
      toast.success(t('license.saved'));
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'security', 'license-compliance'] });
      void qc.invalidateQueries({ queryKey: ['repository', repoId, 'asset-detail'] });
      void qc.invalidateQueries({ predicate: ({ queryKey }) => queryKey[0] === 'asset' && queryKey[2] === 'sbom' });
    },
  });

  function edit(value: Partial<LicenseDraft>) {
    if (!saved || !canEdit || save.isPending) return;
    if (save.isError) save.reset();
    setDraft((previous) => ({ baseline: previous?.baseline ?? saved, value: { ...saved, ...previous?.value, ...value } }));
  }

  return (
    <section className="@container min-w-0 px-3 py-4 sm:px-6" data-testid="license-policy-section">
      <h2 className="mb-2.5 flex items-center gap-2 text-lg leading-tight font-semibold tracking-tight text-[var(--text-primary)]">
        <ShieldCheck className="size-5 shrink-0 text-[var(--accent-text)]" />{t('license.title')}
      </h2>
      <div className="grid grid-cols-1 items-start gap-3.5 @min-[850px]:grid-cols-[minmax(0,0.92fr)_minmax(0,1.08fr)]">
        <section className="min-w-0 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)]">
          {!form && <h3 className="border-b border-[var(--border-subtle)] px-4 py-3 text-sm font-semibold text-[var(--text-primary)]">
            {t('license.policy')}
          </h3>}
          {policy.isPending && <p role="status" className="p-4 text-sm text-[var(--text-secondary)]">{t('common.loading')}</p>}
          {policy.isError && <div role="alert" className="flex flex-wrap items-center gap-2 p-4 text-sm text-[var(--status-danger-text)]">
            {t('license.policyError')} <Button variant="secondary" size="sm" onClick={() => void policy.refetch()}>{t('license.retry')}</Button>
          </div>}
          {form && (
            <LicensePolicyEditor form={form} readOnly={!canEdit} submitting={save.isPending} dirty={dirty} onChange={edit}
              onSave={() => save.mutate(changes)} saveError={save.isError} />
          )}
        </section>
        <LicenseCompliancePanel repoId={repoId} activeExemptions={activeExemptions} />
      </div>
    </section>
  );
}

export function LicensePolicyEditor({ form, readOnly, submitting, dirty, onChange, onSave, saveError }: {
  form: LicenseDraft;
  readOnly: boolean;
  submitting: boolean;
  dirty: boolean;
  onChange: (value: Partial<LicenseDraft>) => void;
  onSave: () => void;
  saveError: boolean;
}) {
  const { t } = useI18n();
  const mode = form.licensePolicyMode;
  return (
    <>
      <div className="flex min-h-11 flex-wrap items-center gap-x-2 gap-y-1 border-b border-[var(--border-subtle)] px-4 py-2">
        <h3 className="mr-auto text-sm font-semibold text-[var(--text-primary)]">{t('license.policy')}</h3>
        {dirty && <span role="status" className="flex items-center gap-1 text-xs font-medium text-[var(--status-warning-text)]">
          <CircleAlert className="size-3.5" />{t('license.unsaved')}
        </span>}
        {!readOnly && <Button type="button" size="sm" disabled={!dirty || submitting} onClick={onSave}>
          {submitting ? t('common.saving') : t('license.save')}
        </Button>}
      </div>
      <div className="space-y-2.5 px-4 py-3">
        {saveError && <p role="alert" className="text-xs text-[var(--status-danger-text)]">{t('license.saveError')}</p>}
        <div className="space-y-2">
          <LicenseSegments<LicenseMode> label={t('license.modeGroup')} value={mode} disabled={readOnly || submitting}
            options={licenseModes.map((value) => ({ value, label: t(`license.${value}`) }))}
            onChange={(licensePolicyMode) => onChange({ licensePolicyMode })} />
          <p className="text-xs leading-relaxed text-[var(--text-secondary)]">{t(`license.${mode}Hint`)}</p>
        </div>
        <LicenseTagEditor list="deny" values={form.deniedLicenses} onChange={(deniedLicenses) => onChange({ deniedLicenses })}
          readOnly={readOnly} disabled={submitting} />
        <LicenseTagEditor list="allow" values={form.allowedLicenses} onChange={(allowedLicenses) => onChange({ allowedLicenses })}
          readOnly={readOnly} disabled={submitting} />
        <div className="border-t border-[var(--border-subtle)] pt-2.5">
          <AppSwitch label={t('license.blockUnknown')} description={t('license.unknownHint')} disabled={readOnly || submitting}
            checked={form.blockUnknownLicense} onCheckedChange={(blockUnknownLicense) => onChange({ blockUnknownLicense })} />
        </div>
        <LicenseExemptions rules={form.licenseExemptions} onChange={(licenseExemptions) => onChange({ licenseExemptions })}
          readOnly={readOnly} disabled={submitting} />
      </div>
    </>
  );
}
