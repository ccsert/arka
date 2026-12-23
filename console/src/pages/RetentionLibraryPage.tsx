import { useEffect, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Archive, ArrowUpRight, Plus, Search, ShieldCheck } from 'lucide-react';
import { enqueueRetentionImpact, changeRetentionBindings, previewRetentionBindings, listRetentionDefinitions, publishRetentionDefinition } from '../client/sdk.gen';
import type { Repository, RetentionDefinition, BindingImpactJob } from '../client/types.gen';
import { RetentionVersionDialog } from '../components/RetentionVersionDialog';
import { ImpactJobDialog } from '../components/ImpactJobDialog';
import { RetentionOverviewDialog } from '../components/RetentionOverviewDialog';
import { BindingImpact } from '../components/BindingImpact';
import { Button } from '../components/ui/Button';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { TextInput } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { NumberInput } from '../components/ui/NumberInput';
import { PageHeader } from '../components/ui/PageHeader';
import { AppSelect } from '../components/ui/Select';
import { StatusBadge } from '../components/ui/StatusBadge';
import { AppSwitch } from '../components/ui/Switch';
import { useToast } from '../components/ui/Toast';
import { formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { useRepositoryDirectory } from '../lib/repositoryQueries';

type Binding = { policy: RetentionDefinition; action: 'attach' | 'detach'; previous?: RetentionDefinition; analysis?: BindingImpactJob; analyzedAt?: string };
type Editor = { kind: 'version'; policy: RetentionDefinition } | { kind: 'publish'; source?: RetentionDefinition; previousVersion?: number } | { kind: 'bind'; binding: Binding };
const libraryKey = ['retention-library'];
const muted = 'text-xs text-[var(--text-muted)]';
const link = 'inline-flex items-center gap-1 text-xs text-[var(--accent)] hover:underline';

function PublishForm({ source, previousVersion, close }: { source?: RetentionDefinition; previousVersion?: number; close: () => void }) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [name, setName] = useState(source?.name ?? '');
  const [path, setPath] = useState(source?.pathPrefix ?? '');
  const [all, setAll] = useState(source?.pathPrefix === '');
  const [protect, setProtect] = useState(source?.protectOnly ?? false);
  const [keep, setKeep] = useState(source?.keepLatest ?? 5);
  const [age, setAge] = useState(source?.maxAgeDays ?? 30);
  const publish = useMutation({
    mutationFn: async () => unwrap(await publishRetentionDefinition({ body: {
      name: name.trim(), previousVersion, pathPrefix: all ? '' : path.trim(), allPaths: all,
      protectOnly: protect, keepLatest: protect ? 0 : keep, maxAgeDays: protect ? 0 : age,
    } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: libraryKey });
      close();
    },
    onError: (err) => { toast.apiError(err); void qc.invalidateQueries({ queryKey: libraryKey }); },
  });
  return <Modal open onOpenChange={(open) => { if (!open && !publish.isPending) close(); }}
    title={source ? t('library.revise') : t('library.new')} description={t('library.immutable')}>
    <div className="space-y-4">
      <TextInput label={t('library.name')} value={name} onChange={setName} disabled={Boolean(source)} maxLength={100} />
      <AppSelect label={t('library.action')} value={protect ? 'protect' : 'clean'} onValueChange={(v) => setProtect(v === 'protect')}
        options={[{ value: 'clean', label: t('library.cleanup') }, { value: 'protect', label: t('library.protect') }]} />
      <TextInput label={t('library.path')} value={path} onChange={setPath} placeholder="ci/" disabled={all} maxLength={1024} />
      <AppSwitch checked={all} onCheckedChange={setAll} label={t('library.all')} />
      {!protect && <>
        <div className="grid grid-cols-2 gap-3">
          <NumberInput label={t('library.keep')} value={keep} onChange={setKeep} min={0} max={10000} />
          <NumberInput label={t('repoDetail.maxAge')} value={age} onChange={setAge} min={0} max={3650} />
        </div>
        <p className={muted}>{t(keep || age ? 'library.units' : 'library.limitRequired')}</p>
      </>}
      <div className="flex justify-end gap-2">
        <Button size="sm" variant="secondary" disabled={publish.isPending} onClick={close}>{t('common.cancel')}</Button>
        <Button size="sm" disabled={publish.isPending || !name.trim() || (!all && !path.trim()) || (!protect && !age && !keep)}
          onClick={() => publish.mutate()}>{t('library.publish', { version: (previousVersion ?? 0) + 1 })}</Button>
      </div>
    </div>
  </Modal>;
}

function BindingForm({ binding, repos, focus, close, earlier, choose, showJob }: {
  earlier: RetentionDefinition[]; choose: (value: Binding) => void; showJob: (id: string) => void;
  binding: Binding; repos: Repository[]; focus: string; close: () => void;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const { policy, action, previous } = binding;
  const [filter, setFilter] = useState('');
  const rollback = previous && previous.version > policy.version;
  const [ids, setIds] = useState<string[]>(() => binding.analysis?.change.repoIds ?? (repos.some((r) => r.id === focus) ? [focus] : []));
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
  const blocked = rows?.some((r) => r.status !== 'ready') || (rollback && rows?.length !== ids.length);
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

export function RetentionLibraryPage() {
  const { t } = useI18n();
  const [params, setParams] = useSearchParams();
  const jobId = params.get('impactJob');
  const [includeArchived, setIncludeArchived] = useState(false);
  const [overview, setOverview] = useState(false);
  const showJob = (id: string) => {
    setEditor(undefined);
    const next = new URLSearchParams(params);
    if (id) next.set('impactJob', id);
    else next.delete('impactJob');
    setParams(next, { replace: true });
  };
  const [editor, setEditor] = useState<Editor>();
  const [filter, setFilter] = useState('');
  const repos = useRepositoryDirectory();
  const library = useQuery({ queryKey: libraryKey, queryFn: async () => unwrap(await listRetentionDefinitions()) });
  const definitions = library.data?.items ?? [];
  const hosted = (repos.data?.items ?? []).filter((r) => r.type === 'hosted');
  const focus = hosted.find((r) => r.id === params.get('repo'));
  const bound = new Map<string, Set<string>>();
  const versions = new Map<string, RetentionDefinition[]>();
  for (const def of definitions) {
    const group = versions.get(def.name) ?? [];
    group.push(def);
    versions.set(def.name, group);
    const ids = bound.get(def.name) ?? new Set<string>();
    for (const id of def.repoIds ?? []) ids.add(id);
    bound.set(def.name, ids);
  }
  for (const group of versions.values()) group.sort((a, b) => b.version - a.version);
  const archivedCount = definitions.filter((d) => d.archived).length;
  const listed = definitions.filter((d) => (includeArchived || !d.archived) && (d.name + ' ' + d.pathPrefix).toLowerCase().includes(filter.toLowerCase()));
  const bind = (binding: Binding) => setEditor({ kind: 'bind', binding });
  const close = () => setEditor(undefined);
  const newButton = <Button size="sm" onClick={() => setEditor({ kind: 'publish' })}>
    <Plus className="size-4" />{t('library.new')}
  </Button>;
  function targets({ action, policy, previous }: Binding) {
    return hosted.filter((r) => previous ? previous.repoIds?.includes(r.id) : action === 'detach'
      ? policy.repoIds?.includes(r.id) : !bound.get(policy.name)?.has(r.id));
  }
  function older(source?: RetentionDefinition) {
    return source ? versions.get(source.name)?.filter((d) => !d.archived && d.version < source.version) ?? [] : [];
  }
  function resume(analysis: BindingImpactJob, analyzedAt?: string) {
    const { action, previousId, repoIds } = analysis.change;
    const policy = definitions.find((d) => d.id === analysis.definitionId);
    const previous = definitions.find((d) => d.id === previousId);
    if (!policy || policy.archived || (previousId && !previous) || !repoIds?.length) return;
    const binding = { policy, previous, action, analysis, analyzedAt };
    const eligible = new Set(targets(binding).map((r) => r.id));
    if (repoIds.every((id) => eligible.has(id))) return () => { showJob(''); bind(binding); };
  }
  return <div>
    <PageHeader title={t('nav.retention')} subtitle={t('library.subtitle')} actions={<>
      <Button size="sm" variant="secondary" onClick={() => setOverview(true)}>{t('cleanupOverview.title')}</Button>
      {newButton}
    </>} />
    {focus && <div className="border-b border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-6 py-2">
      <Link className={link} to={`/repositories/${focus.id}?tab=retention`}>{focus.name} · {t('repoDetail.tabRetention')} <ArrowUpRight className="size-3" /></Link>
    </div>}
    {library.isError || repos.isError ? <ErrorState error={library.error ?? repos.error} onRetry={() => { void library.refetch(); void repos.refetch(); }} />
      : library.isLoading || repos.isLoading ? <p className="p-6 text-xs">{t('common.loading')}</p>
      : !definitions.length ? <EmptyState icon={<Archive className="size-4" />} title={t('library.empty')} description={t('library.emptyHint')} />
      : <>
        <div className="flex flex-wrap items-center gap-3 px-6 py-3">
          <div className="min-w-0 max-w-md flex-1 basis-64">
            <TextInput value={filter} onChange={setFilter} inputLabel={t('library.filter')} placeholder={t('library.filter')}
              leftIcon={<Search className="size-3.5" />} clearable />
          </div>
          {archivedCount > 0 && <AppSwitch checked={includeArchived} onCheckedChange={setIncludeArchived}
            label={t('versions.include', { count: archivedCount })} />}
        </div>
        {!listed.length && <EmptyState compact title={t('library.noMatches')} />}
        <div aria-live="polite">
        {listed.map((d) => {
          const family = versions.get(d.name) ?? [];
          const current = family.find((v) => !v.archived);
          const assigned = hosted.filter((r) => d.repoIds?.includes(r.id));
          const prior = assigned.length ? older(d)[0] : undefined;
          return <section key={d.id} className="flex flex-wrap items-start justify-between gap-3 border-t border-[var(--border-subtle)] px-6 py-4">
            <div className="min-w-0 flex-1 basis-80 space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                {d.protectOnly ? <ShieldCheck className="size-4" /> : <Archive className="size-4" />}
                <h2 className="break-all text-sm font-semibold">{d.name}</h2>
                <StatusBadge tone="neutral">v{d.version}</StatusBadge>
                {d.archived && <StatusBadge tone="neutral">{t('versions.archived')}</StatusBadge>}
                <code className="break-all text-xs">{d.pathPrefix || t('library.all')}</code>
              </div>
              <p className={muted}>{d.protectOnly ? t('library.protect') : t(d.keepLatest && d.maxAgeDays ? 'library.summary' : d.keepLatest ? 'library.countOnly' : 'library.ageOnly', { keep: d.keepLatest, age: d.maxAgeDays })}</p>
              <div className="flex flex-wrap gap-3">
                {assigned.map((r) => <Link key={r.id} className={link} to={`/repositories/${r.id}?tab=retention`}>{r.name}<ArrowUpRight className="size-3" /></Link>)}
                {!assigned.length && <span className={muted}>{t('library.unbound')}</span>}
              </div>
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="ghost" onClick={() => setEditor({ kind: 'version', policy: d })}>{t('versions.details')}</Button>
              {(current ?? family[0]) === d && <Button size="sm" variant="ghost" onClick={() => setEditor({ kind: 'publish', source: d, previousVersion: family[0]?.version })}>{t('library.revise')}</Button>}
              {current && current !== d && assigned.length > 0 && <Button size="sm" variant="secondary"
                onClick={() => bind({ policy: current, previous: d, action: 'attach' })}>{t('library.upgrade', { version: current.version })}</Button>}
              {prior && <Button size="sm" variant="secondary"
                onClick={() => bind({ policy: prior, previous: d, action: 'attach' })}>{t('library.rollback')}</Button>}
              {assigned.length > 0 && <Button size="sm" variant="ghost" onClick={() => bind({ policy: d, action: 'detach' })}>{t('library.detach')}</Button>}
              {!d.archived && <Button size="sm" variant="secondary" onClick={() => bind({ policy: d, action: 'attach' })}>{t('library.attach')}</Button>}
            </div>
          </section>;
        })}
        </div>
      </>}
    {overview && <RetentionOverviewDialog close={() => setOverview(false)} />}
    {jobId && <ImpactJobDialog id={jobId} definitions={definitions} repos={hosted} resume={resume} close={() => showJob('')} />}
    {editor?.kind === 'version' && <RetentionVersionDialog policy={editor.policy} versions={versions.get(editor.policy.name) ?? []} close={close} />}
    {editor?.kind === 'publish' && <PublishForm source={editor.source} previousVersion={editor.previousVersion} close={close} />}
    {editor?.kind === 'bind' && <BindingForm earlier={older(editor.binding.previous)} choose={bind} showJob={showJob}
      binding={editor.binding} repos={targets(editor.binding)} focus={focus?.id ?? ''} close={close} />}
  </div>;
}
