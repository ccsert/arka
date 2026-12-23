import { RestoreAction } from './RetentionRecovery';
import { useEffect, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { CalendarClock, History } from 'lucide-react';
import { listRetentionHistory, listRetentionHistoryItems, setRetentionSchedule } from '../../client/sdk.gen';
import type { RetentionPolicy, RetentionRunResult, RetentionSchedule } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ErrorState } from '../../components/ui/ErrorState';
import { Modal } from '../../components/ui/Modal';
import { NumberInput } from '../../components/ui/NumberInput';
import { AppSelect } from '../../components/ui/Select';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { AppSwitch } from '../../components/ui/Switch';
import { useToast } from '../../components/ui/Toast';
import { ApiError, formatBytes, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

const mib = 1024 * 1024;
const muted = 'text-xs leading-5 text-[var(--text-secondary)]';
const windowLabel = (hour: number) => [hour, (hour + 1) % 24].map((h) => String(h).padStart(2, '0') + ':00').join(' – ');
const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
const zones = typeof Intl.supportedValuesOf === 'function' ? Intl.supportedValuesOf('timeZone') : ['Asia/Shanghai', 'Europe/London', 'America/New_York'];

function Limits({ value }: { value: RetentionSchedule }) {
  const { t } = useI18n();
  return <span className={muted}>{t('daily.limits', {
    window: windowLabel(value.hour), zone: value.zone, count: value.maxFiles,
    size: formatBytes(value.maxBytes), percent: value.maxPercent,
  })}</span>;
}

export function DailyRetention({ policy, preview, busy, name }: {
  policy: RetentionPolicy; preview?: RetentionRunResult; busy: boolean; name: string;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [confirmed, setConfirmed] = useState(false);
  const current = policy.schedule;
  const [draft, setDraft] = useState<RetentionSchedule>(current ?? {
    zone: localZone, hour: 2, maxFiles: 100, maxBytes: 1024 * mib, maxPercent: 10, pauseOnBlock: true,
  });
  const change = (patch: Partial<RetentionSchedule>) => {
    setConfirmed(false);
    setDraft({ ...draft, ...patch });
  };
  const id = policy.repoId;
  const key = ['repository', id, 'retention'];
  const update = useMutation({
    mutationFn: async (mode: 'manual' | 'daily') => unwrap(await setRetentionSchedule({
      path: { id }, body: {
        mode, expectedUpdatedAt: policy.updatedAt,
        ...(mode === 'daily' ? { planId: preview?.planId, schedule: draft } : {}),
      },
    })),
    onSuccess: (next) => {
      setOpen(false);
      qc.setQueryData(key, next);
      toast.success(t('toast.saved'));
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 409) {
        setOpen(false);
        toast.error(t('retention.stale'));
        void qc.invalidateQueries({ queryKey: key });
      } else toast.apiError(error);
    },
  });
  const ready = Boolean(policy.scheduleIntervalSeconds && preview?.dryRun && preview.planId && policy.bindings?.some((p) => !p.protectOnly));
  const percent = preview?.repositoryFiles ? preview.deletedAssets * 100 / preview.repositoryFiles : 0;
  const over = preview && (preview.deletedAssets > draft.maxFiles || preview.reclaimedBytes > draft.maxBytes || percent > draft.maxPercent);
  const disabled = busy || update.isPending;
  return <div className="flex flex-wrap items-center justify-between gap-3">
    <div className="min-w-0 space-y-1">
      <div className="flex items-center gap-2 text-sm font-medium"><CalendarClock className="size-4" />{t('daily.title')}</div>
      {current && <><Limits value={current} /><p className={muted}>{t(current.pauseOnBlock ? 'daily.autoPause' : 'daily.tryNext')}</p></>}
      {!policy.scheduleIntervalSeconds ? <p className={muted}>{t('retention.schedulerOff')}</p>
        : !ready && <p className={muted}>{t(current ? 'daily.editHint' : 'daily.preview')}</p>}
    </div>
    <div className="flex gap-2">
      {current && <Button size="sm" variant="secondary" disabled={disabled} onClick={() => update.mutate('manual')}>{t('daily.pause')}</Button>}
      <Button size="sm" variant="secondary" disabled={!ready || disabled} onClick={() => { setConfirmed(false); setOpen(true); }}>
        {t('daily.configure')}
      </Button>
    </div>
    {open && <Modal open size="lg" title={t('daily.configure')} description={name}
      onOpenChange={(next) => { if (!update.isPending) setOpen(next); }}>
      <div className="space-y-4">
        <div className="grid gap-3 sm:grid-cols-2">
          <AppSelect label={t('daily.zone')} searchable value={draft.zone} disabled={disabled}
            options={Array.from(new Set(['UTC', localZone, draft.zone, ...zones]), (zone) => ({ value: zone, label: zone }))}
            onValueChange={(zone) => change({ zone })} />
          <AppSelect label={t('daily.window')} value={String(draft.hour)} disabled={disabled}
            options={Array.from({ length: 24 }, (_, hour) => ({ value: String(hour), label: windowLabel(hour) }))}
            onValueChange={(value) => change({ hour: Number(value) })} />
        </div>
        <div className="grid gap-3 sm:grid-cols-3">
          <NumberInput label={t('daily.files')} value={draft.maxFiles} min={1} max={1000000000}
            disabled={disabled} onChange={(maxFiles) => change({ maxFiles })} />
          <NumberInput label={t('daily.bytes')} value={draft.maxBytes / mib} min={1} max={Math.floor(Number.MAX_SAFE_INTEGER / mib)}
            disabled={disabled} onChange={(n) => change({ maxBytes: n * mib })} />
          <NumberInput label={t('daily.percent')} value={draft.maxPercent} min={1} max={100}
            disabled={disabled} onChange={(maxPercent) => change({ maxPercent })} />
        </div>
        <AppSelect label={t('daily.onBlock')} value={draft.pauseOnBlock ? 'pause' : 'skip'} disabled={disabled}
          options={[{ value: 'pause', label: t('daily.autoPause') }, { value: 'skip', label: t('daily.tryNext') }]}
          onValueChange={(v) => change({ pauseOnBlock: v === 'pause' })} />
        <p className={muted}>{t('daily.help')}</p>
        {preview && <div className="space-y-1 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-3 py-2 text-xs">
          <p>{t('daily.estimate', { count: preview.deletedAssets, total: preview.repositoryFiles ?? 0, size: formatBytes(preview.reclaimedBytes), percent: percent.toFixed(2) })}</p>
          <p className={over ? 'text-[var(--status-warning-text)]' : muted}>{t(over ? 'daily.exceeded' : 'daily.within')}</p>
        </div>}
        <AppSwitch checked={confirmed} disabled={disabled} onCheckedChange={setConfirmed} label={t('daily.ack')} description={t('daily.effect')} />
        <div className="flex justify-end gap-2">
          <Button size="sm" variant="secondary" disabled={disabled} onClick={() => setOpen(false)}>{t('common.cancel')}</Button>
          <Button size="sm" variant="danger" disabled={!ready || !confirmed || disabled} onClick={() => update.mutate('daily')}>{t('daily.enable')}</Button>
        </div>
      </div>
    </Modal>}
  </div>;
}

const pageSize = 10;
function Pages({ offset, total, go }: { offset: number; total: number; go: (n: number) => void }) {
  const { t } = useI18n();
  if (total <= pageSize && !offset) return null;
  return <div className="flex items-center justify-end gap-2 py-2 text-xs">
    <Button size="sm" variant="secondary" disabled={!offset} onClick={() => go(offset - pageSize)}>{t('search.prev')}</Button>
    {offset + 1}–{Math.min(offset + pageSize, total)} / {total}
    <Button size="sm" variant="secondary" disabled={offset + pageSize >= total} onClick={() => go(offset + pageSize)}>{t('search.next')}</Button>
  </div>;
}

export function HistoryPaths({ id, planId, manual }: { id: string; planId: string; manual: boolean }) {
  const { t } = useI18n();
  const [offset, go] = useState(0);
  const items = useQuery({
    queryKey: ['repository', id, 'history', planId, offset],
    queryFn: async () => unwrap(await listRetentionHistoryItems({ path: { id, planId }, query: { offset, limit: pageSize } })),
  });
  if (items.isError) return <ErrorState compact error={items.error} onRetry={() => void items.refetch()} />;
  if (!items.data) return <p className={muted}>{t('common.loading')}</p>;
  return <div className="divide-y divide-[var(--border-subtle)]">
    {items.data.items?.map((row) => <div key={row.path} className="py-2">
      <code className="break-all text-xs">{row.path}</code>
      {!manual && <p className={muted}>{row.derived ? t('retention.derivedReason') : row.policies?.length
        ? t('library.selected', { names: row.policies.join(' · ') })
        : t('retention.matchingGroups', { groups: row.ruleGroups?.join(', ') ?? '' })}</p>}
    </div>)}
    <Pages offset={offset} go={go} total={items.data.total} />
  </div>;
}

export function RetentionHistory({ id, name }: { id: string; name: string }) {
  const { t } = useI18n();
  const [params, setParams] = useSearchParams();
  const [manual, setManual] = useState(false);
  const bin = params.get('history') === 'bin';
  const linked = bin || params.get('history') === '1';
  const open = manual || linked;
  const setOpen = (show: boolean) => {
    setManual(show);
    if (!show && linked) {
      const next = new URLSearchParams(params);
      next.delete('history');
      if (bin) next.delete('tab');
      setParams(next, { replace: true });
    }
  };
  const [offset, go] = useState(0);
  const [selected, select] = useState('');
  useEffect(() => { go(0); select(''); }, [bin]);
  const history = useQuery({
    queryKey: ['repository', id, 'history', bin, offset], enabled: open,
    queryFn: async () => unwrap(await listRetentionHistory({ path: { id }, query: { offset, limit: pageSize, recoverableOnly: bin } })),
  });
  useEffect(() => {
    if (history.data && offset && offset >= history.data.total) go(Math.max(0, offset - pageSize));
  }, [history.data, offset]);
  return <>
    <Button size="sm" variant="secondary" onClick={() => { go(0); select(''); setOpen(true); }}>
      <History className="size-4" />{t('daily.history')}
    </Button>
    {open && <Modal open size="xl" title={t(bin ? 'recovery.bin' : 'daily.history')} description={name} onOpenChange={setOpen}>
      <p className={muted}>{t(bin ? 'recovery.binHint' : 'daily.historyHint')}</p>
      {history.isError ? <ErrorState compact error={history.error} onRetry={() => void history.refetch()} />
        : !history.data ? <p className={muted}>{t('common.loading')}</p>
        : !history.data.total ? <p className="py-8 text-center text-sm">{t(bin ? 'recovery.binEmpty' : 'daily.empty')}</p> : <>
          {history.data.items?.map((row) => <div key={row.planId} className="mt-3 space-y-2 border-t border-[var(--border-subtle)] pt-3">
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <StatusBadge tone={row.blockedBy ? 'warning' : 'success'}>{t(row.restoredAt ? 'recovery.done' : row.blockedBy ? 'daily.blocked' : 'daily.done')}</StatusBadge>
              <span>{row.namedReferences ? t('recovery.tags') : row.manualTarget ? t(row.manualTarget.endsWith('/') ? 'recovery.directory' : 'recovery.file')
                : t(row.scheduled ? 'retention.mode.scheduled' : 'retention.mode.manual')}</span>
              <span className={muted}>{formatDate(row.recordedAt)}</span>
              {row.files > 0 && <Button size="sm" variant="ghost" className="ml-auto" onClick={() => select(selected === row.planId ? '' : row.planId)}>
                {t(selected === row.planId ? 'daily.hide' : row.manualTarget ? 'recovery.showFiles' : 'daily.details')}
              </Button>}
            </div>
            {row.manualTarget && <p className="break-all font-mono text-xs">{row.manualTarget}</p>}
            <div className="text-sm">{t(row.restoredAt ? 'recovery.count' : row.blockedBy ? 'daily.candidates' : 'daily.deleted', { count: row.files, size: formatBytes(row.logicalBytes) })}</div>
            {row.inventory && <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs tabular-nums text-[var(--text-secondary)]">
              <span>{t('cleanupOverview.inventory', { before: row.inventory.beforeFiles, after: row.inventory.afterFiles })}</span>
              <span>{formatBytes(row.inventory.beforeBytes)} → {formatBytes(row.inventory.afterBytes)}</span>
            </div>}
            {row.blockedBy && row.limits?.pauseOnBlock && <p className={muted}>{t('daily.pausedAtBlock')}</p>}
            {row.blockedBy && <p className="text-xs text-[var(--status-warning-text)]">{t(`daily.block.${row.blockedBy}`)}</p>}
            {row.limits && <Limits value={row.limits} />}
            {!!row.versions?.length && <p className={muted}>{row.versions.join(' · ')}</p>}
            <p className="break-all font-mono text-[11px] text-[var(--text-muted)]">{row.planId}</p>
            {row.recoverUntil && <RestoreAction id={id} name={name} row={row} showFiles={() => select(row.planId)} />}
            {selected === row.planId && <HistoryPaths key={row.planId} id={id} planId={row.planId} manual={!!row.manualTarget} />}
          </div>)}
          <Pages offset={offset} go={(n) => { select(''); go(n); }} total={history.data.total} />
        </>}
    </Modal>}
  </>;
}
