import { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { listRetentionDefinitions, setRepositoryQuotas } from '../client/sdk.gen';
import type { Repository, RetentionDefinition } from '../client/types.gen';
import { ApiError, formatBytes, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { GrantBatchDialog } from './GrantBatchDialog';
import { BindingForm, libraryKey } from './RetentionBindingForm';
import { Button } from './ui/Button';
import { ErrorState } from './ui/ErrorState';
import { Modal } from './ui/Modal';
import { NumberInput } from './ui/NumberInput';
import { AppSelect } from './ui/Select';
import { AppSwitch } from './ui/Switch';
import { useToast } from './ui/Toast';

const mib = 1024 * 1024;
const warning = 'text-xs text-[var(--status-warning-text)]';

function QuotaDialog({ repos, close }: { repos: Repository[]; close: () => void }) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const [capacity, setCapacity] = useState(1024);
  const [warn, setWarn] = useState(80);
  const [confirmed, setConfirmed] = useState(false);
  const bytes = capacity * mib;
  const over = (r: Repository) => bytes > 0 && r.totalBytes > bytes;
  const conflict = repos.some(over);
  const changed = repos.filter((r) => r.quotaBytes !== bytes || r.quotaWarnPercent !== warn);
  const save = useMutation({
    mutationFn: async () => unwrapVoid(await setRepositoryQuotas({ body: {
      quotaBytes: bytes, quotaWarnPercent: warn,
      targets: repos.map((r) => ({ repoId: r.id, expectedUpdatedAt: r.updatedAt })),
    } })),
    onSuccess: () => toast.success(t('batch.saved', { count: changed.length })),
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) toast.error(t('batch.stale'));
      else toast.apiError(err);
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ['repositories'] });
      for (const r of repos) void qc.invalidateQueries({ queryKey: ['repository', r.id] });
      close();
    },
  });
  const quota = (n: number) => n ? formatBytes(n) : t('batch.unlimited');
  return <Modal open size="xl" title={t('batch.quota')} description={t('batch.hint')}
    onOpenChange={(open) => { if (!open && !save.isPending) close(); }}>
    <div className="space-y-4">
      <div className="grid grid-cols-2 gap-3">
        <NumberInput label={t('repos.fieldQuotaMiB')} min={0} max={Math.floor(Number.MAX_SAFE_INTEGER / mib)}
          value={capacity} disabled={save.isPending} onChange={(n) => { setCapacity(n); setConfirmed(false); }} />
        <NumberInput label={t('repos.fieldQuotaWarn')} min={1} max={100} value={warn} disabled={save.isPending}
          onChange={(n) => { setWarn(n); setConfirmed(false); }} />
      </div>
      <div className="max-h-64 divide-y divide-[var(--border-subtle)] overflow-auto border-y border-[var(--border-subtle)]">
        {repos.map((r) => <div key={r.id} className="flex flex-wrap items-center justify-between gap-2 py-2 text-xs">
          <span className="break-all font-medium">{r.name}</span>
          <span className={over(r) ? warning : 'text-[var(--text-secondary)]'}>{t('batch.used', { bytes: formatBytes(r.totalBytes) })}</span>
          <span className="tabular-nums">{quota(r.quotaBytes)} · {r.quotaWarnPercent}% → {quota(bytes)} · {warn}%</span>
        </div>)}
      </div>
      {conflict ? <p role="alert" className={warning}>{t('batch.over')}</p> :
        <AppSwitch checked={confirmed} disabled={save.isPending} onCheckedChange={setConfirmed}
          label={t(bytes ? 'batch.review' : 'batch.clear')} />}
      <div className="flex justify-end gap-2">
        <Button size="sm" variant="secondary" disabled={save.isPending} onClick={close}>{t('common.cancel')}</Button>
        <Button size="sm" disabled={!confirmed || conflict || save.isPending || !changed.length}
          onClick={() => save.mutate()}>{t('batch.apply', { count: changed.length })}</Button>
      </div>
    </div>
  </Modal>;
}

function PolicyDialog({ repos, close }: { repos: Repository[]; close: () => void }) {
  const { t } = useI18n();
  const navigate = useNavigate();
  const library = useQuery({ queryKey: libraryKey, queryFn: async () => unwrap(await listRetentionDefinitions()), staleTime: 0 });
  const [policy, setPolicy] = useState<RetentionDefinition>();
  const [choice, choose] = useState('');
  const defs = library.data?.items ?? [];
  const ids = repos.map((r) => r.id);
  const active = defs.filter((d) => !d.archived);
  const target = active.find((d) => d.id === choice);
  const bound = repos.filter((r) => defs.some((d) => d.name === target?.name && d.repoIds?.includes(r.id)));
  if (policy) return <BindingForm repos={repos} focus="" binding={{ policy, action: 'attach', initialIds: ids }}
    close={close} earlier={[]} choose={() => setPolicy(undefined)} showJob={(id) => navigate('/retention?impactJob=' + id)} />;
  return <Modal open title={t('batch.policy')} description={t('batch.policyHint')} onOpenChange={(open) => { if (!open) close(); }}>
    {library.isError ? <ErrorState compact error={library.error} onRetry={() => void library.refetch()} />
      : library.isPending ? <p className="text-xs">{t('common.loading')}</p>
      : !active.length ? <p className="text-xs">{t('library.empty')}</p>
      : <div className="space-y-4">
        <AppSelect searchable label={t('nav.retention')} value={choice} onValueChange={choose}
          options={active.map((d) => ({ value: d.id, label: `${d.name} · v${d.version} · ${d.pathPrefix || t('library.all')}` }))} />
        {bound.length > 0 && <p className={warning}>{t('batch.bound', { names: bound.map((r) => r.name).join(', ') })}</p>}
        <div className="flex justify-end">
          <Button size="sm" disabled={!target || bound.length > 0} onClick={() => setPolicy(target)}>{t('batch.next')}</Button>
        </div>
      </div>}
  </Modal>;
}

export function RepositoryBatch({ selected }: { selected: Repository[] }) {
  const { t } = useI18n();
  const [batch, setBatch] = useState<{ kind: 'quota' | 'policy' | 'grants'; repos: Repository[] }>();
  const close = () => setBatch(undefined);
  return <>
    <Button size="sm" variant="secondary" disabled={selected.some((r) => r.type === 'group' || r.usageRestricted)}
      onClick={() => setBatch({ kind: 'quota', repos: selected })}>{t('batch.quota')}</Button>
    <Button size="sm" variant="secondary" disabled={selected.some((r) => r.type !== 'hosted')}
      onClick={() => setBatch({ kind: 'policy', repos: selected })}>{t('batch.policy')}</Button>
    <Button size="sm" variant="secondary" onClick={() => setBatch({ kind: 'grants', repos: selected })}>{t('grantBatch.title')}</Button>
    {batch?.kind === 'grants' && <GrantBatchDialog repos={batch.repos} close={close} />}
    {batch?.kind === 'quota' && <QuotaDialog repos={batch.repos} close={close} />}
    {batch?.kind === 'policy' && <PolicyDialog repos={batch.repos} close={close} />}
  </>;
}
