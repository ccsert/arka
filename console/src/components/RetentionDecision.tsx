import { AssetHold } from './RetentionHolds';
import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { ShieldCheck } from 'lucide-react';
import { explainRetention, getRepositoryRetention } from '../client/sdk.gen';
import type { RetentionExplanation, RetentionPolicy } from '../client/types.gen';
import { ApiError, formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { Button } from './ui/Button';
import { Modal } from './ui/Modal';
import { StatusBadge } from './ui/StatusBadge';

const muted = 'text-xs leading-5 text-[var(--text-secondary)]';

export function DecisionResult({ policy, data }: { policy: RetentionPolicy; data: RetentionExplanation }) {
  const { t } = useI18n();
  const candidate = data.reason === 'candidate' || data.reason === 'derived';
  const label = (name: string) => {
    const d = policy.bindings?.find((item) => item.name === name);
    return d ? name + ' · v' + d.version : name;
  };
  return data.policyUpdatedAt !== policy.updatedAt
    ? <p role="alert" className={muted}>{t('retention.stale')}</p>
    : <div className="space-y-3 border-t border-[var(--border-subtle)] pt-3 text-sm" role="status">
      <div className="flex flex-wrap items-center gap-2">
        <StatusBadge tone={candidate || data.reason === 'metadata' ? 'warning' : 'success'}>
          {t(candidate ? 'guard.candidate' : data.reason === 'metadata' ? 'guard.rewrite' : 'guard.keep')}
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
        {data.guardPath && <div className="space-y-1 py-2">
          <dt>{t('guard.anchor')}</dt><dd className="break-all font-mono text-[var(--text-secondary)]">{data.guardPath}</dd>
        </div>}
        {data.held && <div className="py-2">{t('holds.matched')}</div>}
        {data.build && <div className="flex justify-between gap-4 py-2">
          <dt>{t('guard.builds')}</dt><dd>{t(data.build === 'promoted' ? 'guard.promoted' : 'guard.build')}</dd>
        </div>}
        {data.protectedPrefix && <div className="flex justify-between gap-4 py-2">
          <dt>{t('guard.directory')}</dt><dd className="break-all font-mono">{data.protectedPrefix}</dd>
        </div>}
      </dl>
      <p className={muted}>{t('guard.readOnly')}</p>
    </div>;
}

function CurrentDecision({ id, path, sha256 }: { id: string; path: string; sha256: string }) {
  const { t } = useI18n();
  const current = useQuery({
    queryKey: ['repository', id, 'file-decision', path],
    queryFn: async ({ signal }) => {
      const response = await getRepositoryRetention({ path: { id }, signal });
      if (response.response?.status === 404) return null;
      const policy = unwrap(response);
      const data = unwrap(await explainRetention({ path: { id }, query: { path }, signal }));
      return { policy, data };
    },
    retry: false, gcTime: 0, refetchOnWindowFocus: false,
  });
  return <div className="space-y-3">
    <p className="break-all font-mono text-xs">{path}</p>
    {current.isPending ? <p role="status" className={muted}>{t('common.loading')}</p>
      : current.isError ? <p role="alert" className={muted}>{t(current.error instanceof ApiError && current.error.status === 404
        ? 'guard.notFound' : 'guard.failed')}</p>
      : current.data ? <DecisionResult {...current.data} /> : <p className={muted}>{t('guard.noPolicy')}</p>}
    {!current.isPending && !current.isError && (!current.data || current.data.policy.fileProtectionSupported) &&
      <AssetHold id={id} path={path} sha256={sha256} />}
    <Link to={`/repositories/${id}?tab=retention`} className="inline-block text-xs text-[var(--accent)] hover:underline">
      {t('guard.open')}
    </Link>
  </div>;
}

export function AssetRetentionDecision({ id, path, name, sha256 }: { id: string; path: string; name: string; sha256: string }) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  return <>
    <Button size="sm" variant="secondary" onClick={() => setOpen(true)}>
      <ShieldCheck className="size-3.5" />{t('guard.explain')}
    </Button>
    {open && <Modal open size="lg" title={t('guard.explain')} description={name} onOpenChange={setOpen}>
      <CurrentDecision id={id} path={path} sha256={sha256} />
    </Modal>}
  </>;
}
