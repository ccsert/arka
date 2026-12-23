import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { listAuditEvents, setRetentionArchive } from '../client/sdk.gen';
import type { AuditEvent, RetentionDefinition } from '../client/types.gen';
import { formatDate, unwrap, unwrapVoid } from '../lib/api';
import { resolveActionMeta } from '../lib/auditCatalog';
import { useI18n } from '../lib/i18n';
import { Button } from './ui/Button';
import { ErrorState } from './ui/ErrorState';
import { Modal } from './ui/Modal';
import { AppSelect } from './ui/Select';
import { useToast } from './ui/Toast';

const muted = 'text-xs leading-5 text-[var(--text-muted)]';
const pageSize = 5;

function VersionLog({ id }: { id: string }) {
  const { t } = useI18n();
  const [offset, go] = useState(0);
  const log = useQuery({
    queryKey: ['retention-version-log', id, offset], staleTime: 0,
    queryFn: async ({ signal }) => unwrap(await listAuditEvents({ query: { q: id, action: 'retention.', limit: pageSize, offset }, signal })),
  });
  function describe(event: AuditEvent) {
    const detail = event.detail;
    if (event.action === 'retention.bindings' && detail && typeof detail === 'object' &&
        'repoIds' in detail && Array.isArray(detail.repoIds) && 'action' in detail) {
      const key = detail.action === 'detach' ? 'versions.detached' : 'previousId' in detail ? 'versions.switched' : 'versions.bound';
      return t(key, { count: detail.repoIds.length });
    }
    const meta = resolveActionMeta(event.action);
    return meta.labelKey ? t(meta.labelKey) : meta.fallbackLabel;
  }
  if (log.isError) return <ErrorState compact error={log.error} onRetry={() => void log.refetch()} />;
  if (!log.data) return <p className={muted}>{t('common.loading')}</p>;
  const rows = log.data.items?.filter((e) => e.resourceId === id && e.resourceType === 'retention_definition');
  return <div className="space-y-1 text-xs">
    <h3 className="mb-2 font-medium">{t('versions.log')}</h3>
    {!rows?.length && <p className={muted}>{t('versions.empty')}</p>}
    {rows?.map((event) => <div key={event.id} className="flex flex-wrap items-baseline justify-between gap-x-2">
      <span className="break-all">{describe(event)} · {event.actor}</span>
      <span className={muted}>{formatDate(event.createdAt)}</span>
    </div>)}
    {(offset > 0 || log.data.total > pageSize) && <div className="flex justify-end gap-2">
      <Button size="sm" variant="ghost" disabled={!offset} onClick={() => go(offset - pageSize)}>{t('search.prev')}</Button>
      <Button size="sm" variant="ghost" disabled={offset + pageSize >= log.data.total} onClick={() => go(offset + pageSize)}>{t('search.next')}</Button>
    </div>}
  </div>;
}

export function RetentionVersionDialog({ policy, versions, close }: {
  policy: RetentionDefinition; versions: RetentionDefinition[]; close: () => void;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const choices = versions.filter((d) => d.id !== policy.id);
  const [base, setBase] = useState(() => choices.find((d) => d.version < policy.version) ?? choices[0]);
  const [confirm, setConfirm] = useState(false);
  const bound = Boolean(policy.repoIds?.length);
  const action = policy.archived ? 'versions.restore' : 'versions.archive';
  const change = useMutation({
    mutationFn: async () => unwrapVoid(await setRetentionArchive({
      path: { id: policy.id }, body: { archived: !policy.archived, expectedRevision: policy.stateRevision },
    })),
    onSuccess: () => toast.success(t(policy.archived ? 'versions.restored' : 'versions.archived')),
    onError: (error) => toast.apiError(error),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ['retention-library'] });
      close();
    },
  });
  const fields = (d: RetentionDefinition) => [
    d.pathPrefix || t('library.all'), t(d.protectOnly ? 'library.protect' : 'library.cleanup'),
    d.keepLatest || '—', d.maxAgeDays || '—',
  ];
  const previous = base && fields(base);
  const values = fields(policy);
  const labels = ['library.path', 'library.action', 'library.keep', 'repoDetail.maxAge'] as const;
  return <Modal open size="xl" title={`${policy.name} · v${policy.version}`} description={formatDate(policy.createdAt)}
    onOpenChange={(open) => { if (!open && !change.isPending) close(); }}>
    <div className="space-y-4">
      {base && <AppSelect label={t('versions.compare')} value={base.id}
        options={choices.map((d) => ({ value: d.id, label: `v${d.version} · ${d.pathPrefix || t('library.all')}${d.archived ? ' · ' + t('versions.archived') : ''}` }))}
        onValueChange={(id) => setBase(choices.find((d) => d.id === id))} />}
      <div className="divide-y divide-[var(--border-subtle)] border-y border-[var(--border-subtle)] text-xs">
        <div className="grid grid-cols-3 gap-3 py-2 font-semibold">
          <span>{t('versions.field')}</span><span>{base && `v${base.version}`}</span><span>v{policy.version}</span>
        </div>
        {labels.map((label, i) => {
          const value = values[i];
          const changed = previous && previous[i] !== value;
          return <div key={label} className="grid grid-cols-3 gap-3 py-2">
            <span className={muted}>{t(label)}</span>
            <span className="break-all">{previous?.[i]}</span>
            <span className={changed ? 'break-all font-semibold text-[var(--accent-text)]' : 'break-all'}>{changed && '→ '}{value}</span>
          </div>;
        })}
      </div>
      <VersionLog id={policy.id} />
      <div className="space-y-2 border-t border-[var(--border-subtle)] pt-3">
        <p className={muted}>{t(bound ? 'versions.inUse' : policy.archived ? 'versions.restoreHint' : 'versions.archiveHint')}</p>
        <div className="flex flex-wrap justify-end gap-2">
          {confirm && <Button size="sm" variant="secondary" disabled={change.isPending} onClick={() => setConfirm(false)}>{t('common.cancel')}</Button>}
          {!bound && <Button size="sm" variant={policy.archived ? 'primary' : 'danger'} disabled={change.isPending}
            onClick={() => confirm || policy.archived ? change.mutate() : setConfirm(true)}>{t(confirm ? 'versions.confirm' : action)}</Button>}
        </div>
      </div>
    </div>
  </Modal>;
}
