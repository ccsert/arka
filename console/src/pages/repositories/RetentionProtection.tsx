import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { ShieldCheck } from 'lucide-react';
import { explainRetention, setRetentionProtection } from '../../client/sdk.gen';
import type { RetentionPolicy, SetRetentionProtectionRequest } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { TextInput } from '../../components/ui/Input';
import { Modal } from '../../components/ui/Modal';
import { AppSelect } from '../../components/ui/Select';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { useToast } from '../../components/ui/Toast';
import { ApiError, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

const muted = 'text-xs leading-5 text-[var(--text-secondary)]';
const modes = ['off', 'promoted', 'all'] as const;

function FileDecision({ policy }: { policy: RetentionPolicy }) {
  const { t } = useI18n();
  const [path, setPath] = useState('');
  const query = useMutation({
    mutationFn: async (file: string) => unwrap(await explainRetention({
      path: { id: policy.repoId }, query: { path: file },
    })),
  });
  const submit = () => { if (path && !query.isPending) query.mutate(path); };
  const data = query.data;
  const label = (name: string) => {
    const d = policy.bindings?.find((item) => item.name === name);
    return d ? name + ' · v' + d.version : name;
  };
  return <div className="space-y-3">
    <div className="flex items-end gap-2">
      <TextInput label={t('guard.file')} value={path} placeholder={t('guard.example')} className="min-w-0 flex-1"
        onChange={(value) => { setPath(value); query.reset(); }} disabled={query.isPending}
        onKeyDown={(e) => { if (e.key === 'Enter') submit(); }} />
      <Button disabled={!path || query.isPending} onClick={submit}>
        {t(query.isPending ? 'common.loading' : 'guard.check')}
      </Button>
    </div>
    {query.isError && <p role="alert" className={muted}>{t(query.error instanceof ApiError && query.error.status === 404
      ? 'guard.notFound' : 'guard.failed')}</p>}
    {data && (data.policyUpdatedAt !== policy.updatedAt
      ? <p role="alert" className={muted}>{t('retention.stale')}</p>
      : <div className="space-y-3 border-t border-[var(--border-subtle)] pt-3 text-sm" role="status">
        <div className="flex flex-wrap items-center gap-2">
          <StatusBadge tone={data.reason === 'candidate' ? 'warning' : 'success'}>
            {t(data.reason === 'candidate' ? 'guard.candidate' : 'guard.keep')}
          </StatusBadge>
          <span className={muted}>{formatDate(data.evaluatedAt)}</span>
        </div>
        <p>{t(`guard.reason.${data.reason}`)}</p>
        <dl className="divide-y divide-[var(--border-subtle)] border-y border-[var(--border-subtle)] text-xs">
          {data.conditions?.map((c) => <div className="flex justify-between gap-4 py-2" key={c.group}>
            <dt className="min-w-0 break-all">{c.policy ? label(c.policy) : t('guard.group', { n: c.group })}</dt>
            <dd className="text-right text-[var(--text-secondary)]">
              {t(`guard.condition.${c.outcome}`)}
              {c.policy && data.keptBy?.includes(c.policy) && <p className="mt-1 font-medium text-[var(--status-success-text)]">
                {t('guard.floor', { count: policy.bindings?.find((item) => item.name === c.policy)?.keepLatest ?? 0 })}
              </p>}
            </dd>
          </div>)}
          {data.protectedBy?.map((name) => <div className="flex justify-between gap-4 py-2" key={name}>
            <dt className="break-all">{label(name)}</dt><dd>{t('guard.protectOnly')}</dd>
          </div>)}
          {data.build && <div className="flex justify-between gap-4 py-2">
            <dt>{t('guard.builds')}</dt><dd>{t(data.build === 'promoted' ? 'guard.promoted' : 'guard.build')}</dd>
          </div>}
          {data.protectedPrefix && <div className="flex justify-between gap-4 py-2">
            <dt>{t('guard.directory')}</dt><dd className="break-all font-mono">{data.protectedPrefix}</dd>
          </div>}
        </dl>
        <p className={muted}>{t('guard.readOnly')}</p>
      </div>)}
  </div>;
}

export function RetentionProtection({ policy, name, busy }: {
  policy: RetentionPolicy; name: string; busy: boolean;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const [dialog, open] = useState<'settings' | 'explain'>();
  const current = policy.buildProtection ?? 'off';
  const [mode, setMode] = useState<SetRetentionProtectionRequest['buildProtection']>(current);
  const [prefix, setPrefix] = useState(policy.protectedPrefix ?? '');
  const automatic = policy.enabled && !policy.manualOnly;
  const key = ['repository', policy.repoId, 'retention'];
  const save = useMutation({
    mutationFn: async () => unwrap(await setRetentionProtection({
      path: { id: policy.repoId },
      body: { expectedUpdatedAt: policy.updatedAt, buildProtection: mode, protectedPrefix: prefix },
    })),
    onSuccess: (updated) => {
      open(undefined);
      qc.setQueryData(key, updated);
      toast.success(t('toast.saved'));
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 409) {
        open(undefined);
        void qc.invalidateQueries({ queryKey: key });
        toast.error(t('retention.stale'));
      } else toast.apiError(error);
    },
  });
  const invalid = prefix !== '' && (!prefix.endsWith('/') || prefix.trim() !== prefix ||
    prefix.startsWith('/') || prefix.includes('//') || prefix.includes('\\') || prefix.split('/').some((s) => s === '.' || s === '..'));
  const changed = mode !== current || prefix !== (policy.protectedPrefix ?? '');
  return <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--border-subtle)] py-3">
    <div className="min-w-0">
      <p className="flex items-center gap-2 text-sm font-medium">
        <ShieldCheck className="size-4" />{t('guard.title')}
      </p>
      <p className={muted}>{t(`guard.mode.${current}`)}
        {policy.protectedPrefix && <span className="break-all font-mono"> · {policy.protectedPrefix}</span>}
      </p>
      {automatic && <p className={muted}>{t('guard.pause')}</p>}
    </div>
    <div className="flex flex-wrap gap-2">
      <Button size="sm" variant="secondary" disabled={busy} onClick={() => open('explain')}>{t('guard.explain')}</Button>
      <Button size="sm" variant="secondary" disabled={busy || automatic} onClick={() => {
        setMode(current); setPrefix(policy.protectedPrefix ?? ''); open('settings');
      }}>{t('guard.settings')}</Button>
    </div>
    {dialog && <Modal open size="lg" title={t(dialog === 'explain' ? 'guard.explain' : 'guard.settings')}
      description={name} onOpenChange={(visible) => { if (!visible && !save.isPending) open(undefined); }}>
      {dialog === 'explain' ? <FileDecision policy={policy} /> : <div className="space-y-4">
        <AppSelect label={t('guard.builds')} ariaLabel={t('guard.builds')} value={mode} disabled={save.isPending}
          options={modes.map((value) => ({ value, label: t(`guard.mode.${value}`) }))}
          onValueChange={(value) => { const choice = modes.find((m) => m === value); if (choice) setMode(choice); }} />
        <p className={muted}>{t('guard.scope')}</p>
        <TextInput label={t('guard.directory')} value={prefix} maxLength={4096} disabled={save.isPending}
          onChange={setPrefix} placeholder={t('guard.prefixExample')} hint={t('guard.prefixHint')} />
        {invalid && <p role="alert" className="text-xs text-[var(--status-danger-text)]">{t('guard.invalid')}</p>}
        <p className={muted}>{t('guard.effect')}</p>
        <div className="flex justify-end gap-2">
          <Button variant="secondary" disabled={save.isPending} onClick={() => open(undefined)}>{t('common.cancel')}</Button>
          <Button disabled={busy || automatic || invalid || !changed || save.isPending} onClick={() => save.mutate()}>
            {t(save.isPending ? 'common.saving' : 'common.save')}
          </Button>
        </div>
      </div>}
    </Modal>}
  </div>;
}
