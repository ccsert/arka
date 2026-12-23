import { useEffect, useRef, useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { changeRetentionBindings, enqueueRetentionImpact, previewRetentionBindings } from '../client/sdk.gen';
import type { Repository, RetentionDefinition, BindingImpactJob } from '../client/types.gen';
import { formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { BindingImpact } from './BindingImpact';
import { Button } from './ui/Button';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';
import { AppSelect } from './ui/Select';
import { AppSwitch } from './ui/Switch';
import { useToast } from './ui/Toast';

const muted = 'text-xs text-[var(--text-muted)]';
export const libraryKey = ['retention-library'];
export type Binding = { policy: RetentionDefinition; initialIds?: string[]; action: 'attach' | 'detach'; previous?: RetentionDefinition; analysis?: BindingImpactJob; analyzedAt?: string };

export function BindingForm({ binding, repos, focus, close, earlier, choose, showJob }: {
  earlier: RetentionDefinition[]; choose: (value: Binding) => void; showJob: (id: string) => void;
  binding: Binding; repos: Repository[]; focus: string; close: () => void;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const { policy, action, previous } = binding;
  const [filter, setFilter] = useState('');
  const rollback = previous && previous.version > policy.version;
  const [ids, setIds] = useState<string[]>(() => binding.analysis?.change.repoIds ?? binding.initialIds ?? (repos.some((r) => r.id === focus) ? [focus] : []));
  const [savedReport, setSavedReport] = useState(binding.analysis?.report);
  const request = { path: { id: policy.id }, body: { action, repoIds: ids, previousId: previous?.id } };
  const enqueue = useMutation({
    mutationFn: async () => unwrap(await enqueueRetentionImpact(request)),
    onSuccess: (job) => {
      void qc.invalidateQueries({ queryKey: ['jobs'] });
      showJob(job.id);
    },
    onError: (err) => toast.apiError(err),
  });
  const active = useRef<AbortController | null>(null);
  useEffect(() => () => active.current?.abort(), []);
  const impact = useMutation({
    mutationFn: async () => {
      const controller = new AbortController();
      active.current = controller;
      setSavedReport(undefined);
      return unwrap(await previewRetentionBindings({ ...request, signal: controller.signal }));
    },
    onError: (err) => { if (!active.current?.signal.aborted) toast.apiError(err); },
    onSettled: () => { active.current = null; },
  });
  const report = impact.data ?? savedReport;
  const rows = report?.items;
  const requiresReview = rollback || Boolean(binding.initialIds);
  const blocked = rows?.some((r) => r.status !== 'ready') || (requiresReview && rows?.length !== ids.length);
  const update = useMutation({
    mutationFn: async () => unwrapVoid(await changeRetentionBindings(request)),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: libraryKey });
      for (const id of ids) void qc.invalidateQueries({ queryKey: ['repository', id, 'retention'] });
      close();
    },
    onError: (err) => {
      setSavedReport(undefined);
      impact.reset();
      toast.apiError(err);
      void qc.invalidateQueries({ queryKey: libraryKey });
    },
  });
  const busy = update.isPending || impact.isPending || enqueue.isPending;
  const title = previous ? t(rollback ? 'library.rollbackTo' : 'library.upgrade', { version: policy.version }) : t(action === 'attach' ? 'library.attach' : 'library.detach');
  const visible = repos.filter((r) => r.name.toLowerCase().includes(filter.trim().toLowerCase()));
  const remaining = visible.filter((r) => !ids.includes(r.id)).map((r) => r.id);
  const overLimit = remaining.length + ids.length > 100;
  function select(next: string[]) {
    setSavedReport(undefined);
    impact.reset();
    setIds(next);
  }
  return <Modal open size="lg" title={title} description={t('library.bindHint')}
    onOpenChange={(open) => { if (!open && !update.isPending && !enqueue.isPending) close(); }}>
    <div className="space-y-3">
      <div className="break-words text-sm font-medium">{policy.name} {previous && <>v{previous.version} → </>}v{policy.version}</div>
      {rollback && <>
        {earlier.length > 1 && <AppSelect label={t('library.target')} value={policy.id} disabled={busy}
          options={earlier.map((d) => ({ value: d.id, label: `v${d.version} · ${d.pathPrefix || t('library.all')}` }))}
          onValueChange={(id) => {
            const target = earlier.find((d) => d.id === id);
            if (target) {
              setSavedReport(undefined);
              impact.reset();
              choose({ previous, policy: target, action: 'attach' });
            }
          }} />}
        <p className="text-xs text-[var(--status-warning-text)]">{t('library.rollbackHint')}</p>
      </>}
      {(previous ? [previous, policy] : [policy]).map((d) => <p className={muted} key={d.id}>
        v{d.version} · {d.pathPrefix || t('library.all')} · {d.protectOnly ? t('library.protect')
          : t(d.keepLatest && d.maxAgeDays ? 'library.summary' : d.keepLatest ? 'library.countOnly' : 'library.ageOnly', { keep: d.keepLatest, age: d.maxAgeDays })}
      </p>)}
      {action === 'detach' && <p className="text-xs text-[var(--status-warning-text)]">{t('library.removeHint')}</p>}
      <TextInput value={filter} onChange={setFilter} inputLabel={t('library.filterRepos')} placeholder={t('library.filterRepos')} clearable />
      {repos.length > 1 && <div className="flex flex-wrap items-center gap-2">
        <span className={muted}>{t('library.selection', { count: ids.length, matches: visible.length })}</span>
        <Button size="sm" variant="ghost" disabled={busy || overLimit || !remaining.length}
          onClick={() => select([...ids, ...remaining])}>{t('library.selectMatches')}</Button>
        <Button size="sm" variant="ghost" disabled={busy || !ids.length} onClick={() => select([])}>{t('library.clearAll')}</Button>
        {overLimit && <p className={muted}>{t('library.narrow')}</p>}
      </div>}
      <div className="max-h-64 divide-y divide-[var(--border-subtle)] overflow-y-auto">
        {visible.map((r) => <div key={r.id} className="py-2">
          <AppSwitch label={r.name} description={r.format} checked={ids.includes(r.id)}
            disabled={busy || (!ids.includes(r.id) && ids.length >= 100)}
            onCheckedChange={(on) => select(on ? [...ids, r.id] : ids.filter((id) => id !== r.id))} />
        </div>)}
        {!visible.length && <p className={muted}>{t('library.noTargets')}</p>}
      </div>
      {savedReport && binding.analyzedAt && <p className={muted}>{t('impact.snapshot', { date: formatDate(binding.analyzedAt) })}</p>}
      {rows && <BindingImpact rows={rows} repos={repos} />}
      {!rows && ids.length > 0 && <p className="max-h-24 overflow-y-auto break-words text-xs">{repos.filter((r) => ids.includes(r.id)).map((r) => r.name).join(' · ')}</p>}
      <div className="flex flex-wrap justify-end gap-2">
        <Button size="sm" variant="secondary" disabled={busy || !ids.length}
          onClick={() => enqueue.mutate()}>{t('impact.enqueue')}</Button>
        <Button size="sm" variant="secondary" disabled={busy || !ids.length}
          onClick={() => impact.mutate()}>{t(impact.isPending ? 'impact.checking' : 'impact.check')}</Button>
        <Button size="sm" variant="secondary" disabled={update.isPending || enqueue.isPending} onClick={close}>{t('common.cancel')}</Button>
        <Button size="sm" variant={rollback || action === 'detach' ? 'danger' : 'primary'} disabled={!ids.length || busy || blocked}
          onClick={() => update.mutate()}>{title} ({ids.length})</Button>
      </div>
    </div>
  </Modal>;
}
