import { retentionInputsChanged } from '../../lib/retentionRevision';
import { useEffect, useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { ReferenceGraphSummary } from '../../components/ReferenceGraphSummary';
import { ArchiveRestore } from 'lucide-react';
import { restoreRetention, setRecoveryDays } from '../../client/sdk.gen';
import type { RecoveryConflict, RetentionHistoryEntry, RetentionPolicy } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { Modal } from '../../components/ui/Modal';
import { NumberInput } from '../../components/ui/NumberInput';
import { AppSwitch } from '../../components/ui/Switch';
import { useToast } from '../../components/ui/Toast';
import { ApiError, formatBytes, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

const muted = 'text-xs leading-5 text-[var(--text-secondary)]';

export function RecoverySettings({ policy, name, busy }: {
  policy: RetentionPolicy; name: string; busy: boolean;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const current = policy.recoveryDays ?? 0;
  const [open, setOpen] = useState(false);
  const [days, setDays] = useState(current || 7);
  const [enabled, setEnabled] = useState(Boolean(current));
  const automatic = policy.enabled && !policy.manualOnly;
  const key = ['repository', policy.repoId, 'retention'];
  const save = useMutation({
    mutationFn: async () => unwrap(await setRecoveryDays({
      path: { id: policy.repoId }, body: { days: enabled ? days : 0, expectedUpdatedAt: policy.updatedAt },
    })),
    onSuccess: (saved) => {
      setOpen(false);
      qc.setQueryData(key, saved);
      toast.success(t('toast.saved'));
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 409) {
        setOpen(false);
        void qc.invalidateQueries({ queryKey: key });
        toast.error(t('retention.stale'));
      } else toast.apiError(error);
    },
  });
  return <div className="flex flex-wrap items-center justify-between gap-3 border-y border-[var(--border-subtle)] py-3">
    <div>
      <p className="flex items-center gap-2 text-sm font-medium">
        <ArchiveRestore className="size-4" />{t('recovery.title')}
        <span className={muted}>{current ? t('recovery.duration', { days: current }) : t('recovery.off')}</span>
      </p>
      <p className={muted}>{t(automatic ? 'recovery.pause' : current ? 'recovery.openHistory' : 'recovery.scope')}</p>
    </div>
    <Button size="sm" variant="secondary" disabled={busy || automatic} onClick={() => {
      setDays(current || 7);
      setEnabled(Boolean(current));
      setOpen(true);
    }}>{t('recovery.settings')}</Button>
    {open && <Modal open title={t('recovery.settings')} description={name}
      onOpenChange={(next) => { if (!save.isPending) setOpen(next); }}>
      <div className="space-y-4">
        <AppSwitch checked={enabled} onCheckedChange={setEnabled} disabled={save.isPending}
          label={t('recovery.enable')} description={t('recovery.scope')} />
        {enabled && <NumberInput label={t('recovery.days')} min={1} max={30} value={days} onChange={setDays} disabled={save.isPending} />}
        <p className={muted}>{t('recovery.holds')}</p>
        {!!current && !enabled && <p className="text-xs text-[var(--status-warning-text)]">{t('recovery.disableHint')}</p>}
        <div className="flex justify-end gap-2">
          <Button size="sm" variant="secondary" disabled={save.isPending} onClick={() => setOpen(false)}>{t('common.cancel')}</Button>
          <Button size="sm" variant={enabled ? 'primary' : 'danger'} disabled={busy || save.isPending || (enabled ? days : 0) === current}
            onClick={() => save.mutate()}>{t('recovery.save')}</Button>
        </div>
      </div>
    </Modal>}
  </div>;
}

function ConflictDetails({ items, total }: { items: RecoveryConflict[]; total: number }) {
  const { t } = useI18n();
  return <div className="space-y-2 text-xs">
    {items.map((item) => <div key={item.kind + item.path} className="space-y-1 border-t border-[var(--border-subtle)] pt-2">
      <p className="break-all font-mono">{item.path}</p>
      <p>{t(item.kind === 'index_missing' ? 'bin.missing' : item.kind === 'index_changed' ? 'bin.changed'
        : item.savedSha256 === item.currentSha256 ? 'bin.same' : 'bin.different')}</p>
      <p className={muted}>{t(item.kind === 'occupied' ? 'bin.saved' : 'bin.expected')} <code className="break-all select-all">{item.savedSha256}</code></p>
      {item.currentSha256 && <p className={muted}>{t('bin.current')} <code className="break-all select-all">{item.currentSha256}</code></p>}
    </div>)}
    {total > items.length && <p className={muted}>{t('bin.sample', { count: items.length, total })}</p>}
  </div>;
}

export function RestoreAction({ id, name, row, showFiles, onRestored }: {
  id: string; name: string; row: Pick<RetentionHistoryEntry, 'planId' | 'recoverUntil' | 'restoredAt'>;
  showFiles?: () => void; onRestored?: () => void;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [confirmed, setConfirmed] = useState(false);
  const [now, setNow] = useState(Date.now);
  const action = useMutation({
    mutationFn: async (token?: string) => unwrap(await restoreRetention({
      path: { id, planId: row.planId }, body: token ? { action: 'restore', token } : { action: 'preview' },
    })),
    onSuccess: (result) => {
      setConfirmed(false);
      if (!result.restoredAt) return;
      retentionInputsChanged(qc, id);
      toast.success(t('recovery.success'));
      if (result.dependencies) {
        for (const key of ['oci-images', 'oci-tags', 'oci-manifest']) {
          void qc.invalidateQueries({ queryKey: [key, name] });
        }
      }
      for (const key of [['repository', id], ['repositories'], ['overview'], ['search'], ['retention-overview'], ['storage-pools'], ['recovery-bin']]) {
        void qc.invalidateQueries({ queryKey: key });
      }
      onRestored?.();
    },
    onError: (error) => {
      setConfirmed(false);
      if (error instanceof ApiError && error.status === 409) {
        toast.error(t('recovery.stale'));
        void qc.invalidateQueries({ queryKey: ['recovery-bin'] });
        void qc.invalidateQueries({ queryKey: ['repository', id] });
      } else toast.apiError(error);
    },
  });
  const result = action.data;
  const restored = result?.restoredAt ?? row.restoredAt;
  const deadline = result?.expiresAt ?? row.recoverUntil;
  useEffect(() => {
    if (!deadline || restored) return;
    const remaining = Date.parse(deadline) - Date.now();
    if (remaining <= 0) { if (now < Date.parse(deadline)) setNow(Date.now()); return; }
    const timer = window.setTimeout(() => setNow(Date.now()), Math.min(remaining + 50, 2_147_483_647));
    return () => window.clearTimeout(timer);
  }, [deadline, restored, now]);
  if (restored) return <p className="text-xs text-[var(--status-success-text)]">{t('recovery.restored', { time: formatDate(restored) })}</p>;
  if (!row.recoverUntil) return null;
  if (Date.parse(row.recoverUntil) <= now) return <p className={muted}>{t('recovery.expired')}</p>;
  const valid = result?.token && result.expiresAt && Date.parse(result.expiresAt) > now;
  const used = result?.usedBytes ?? 0;
  return <div className="space-y-2 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-subtle)] p-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <span className={muted}>{t('recovery.until', { time: formatDate(row.recoverUntil) })}</span>
      {!valid && <Button variant="secondary" size="sm" disabled={action.isPending} onClick={() => {
        showFiles?.();
        setConfirmed(false);
        action.mutate(undefined);
      }}>{t(action.isPending ? 'common.loading' : 'recovery.preview')}</Button>}
    </div>
    {result && <>
      {result.token && <p className="text-xs">{result.metadataFiles
        ? t('recovery.rebuild', { count: result.files, size: formatBytes(result.bytes), indexes: result.metadataFiles,
          after: formatBytes(used + result.bytes + (result.metadataBytesDelta ?? 0)) })
        : t('recovery.estimate', { count: result.files, size: formatBytes(result.bytes),
          before: formatBytes(used), after: formatBytes(used + result.bytes) })}</p>}
      {result.dependencies && <ReferenceGraphSummary graph={result.dependencies} />}
      {result.dependencies && !result.dependencies.complete
        ? <p role="alert" className="text-xs text-[var(--status-warning-text)]">{t('graph.blocked')}</p>
        : result.conflicts > 0 ? <><p role="alert" className="break-all text-xs text-[var(--status-warning-text)]">
        {t(result.metadataFiles ? 'recovery.indexConflict' : 'recovery.conflict', { count: result.conflicts, path: result.firstConflict ?? '' })}</p>
          {!!result.conflictItems?.length && <ConflictDetails items={result.conflictItems} total={result.conflicts} />}
        </>
        : !result.token ? <p role="alert" className="text-xs text-[var(--status-warning-text)]">
          {t('recovery.quota', { quota: formatBytes(result.quotaBytes ?? 0) })}</p>
        : !valid ? <p className={muted}>{t('recovery.stale')}</p>
        : <>
          <AppSwitch checked={confirmed} onCheckedChange={setConfirmed} label={t('recovery.ack')}
            description={t(result.metadataFiles ? 'recovery.indexImpact' : 'recovery.impact', { time: formatDate(result.expiresAt) })} />
          <div className="flex justify-end gap-2">
            <Button size="sm" variant="secondary" onClick={() => { setConfirmed(false); action.reset(); }}>{t('common.cancel')}</Button>
            <Button size="sm" disabled={!confirmed || action.isPending} onClick={() => action.mutate(result.token)}>{t('recovery.confirm')}</Button>
          </div>
        </>}
    </>}
  </div>;
}
