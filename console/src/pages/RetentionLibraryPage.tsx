import { useEffect, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Archive, ArrowUpRight, Plus, Search, ShieldCheck } from 'lucide-react';
import { changeRetentionBindings, previewRetentionBindings, listRetentionDefinitions, publishRetentionDefinition } from '../client/sdk.gen';
import type { Repository, RetentionDefinition } from '../client/types.gen';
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
import { unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { useRepositoryDirectory } from '../lib/repositoryQueries';

type Binding = { policy: RetentionDefinition; action: 'attach' | 'detach'; previous?: RetentionDefinition };
type Editor = { kind: 'publish'; source?: RetentionDefinition } | { kind: 'bind'; binding: Binding };
const libraryKey = ['retention-library'];
const muted = 'text-xs text-[var(--text-muted)]';
const link = 'inline-flex items-center gap-1 text-xs text-[var(--accent)] hover:underline';

function PublishForm({ source, close }: { source?: RetentionDefinition; close: () => void }) {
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
      name: name.trim(), previousVersion: source?.version, pathPrefix: all ? '' : path.trim(), allPaths: all,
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
          onClick={() => publish.mutate()}>{t('library.publish', { version: (source?.version ?? 0) + 1 })}</Button>
      </div>
    </div>
  </Modal>;
}

function BindingForm({ binding, repos, focus, close }: {
  binding: Binding; repos: Repository[]; focus: string; close: () => void;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const { policy, action, previous } = binding;
  const [filter, setFilter] = useState('');
  const [ids, setIds] = useState<string[]>(() => repos.some((r) => r.id === focus) ? [focus] : []);
  const active = useRef<AbortController | null>(null);
  useEffect(() => () => active.current?.abort(), []);
  const impact = useMutation({
    mutationFn: async () => {
      const controller = new AbortController();
      active.current = controller;
      return unwrap(await previewRetentionBindings({
        path: { id: policy.id }, body: { action, repoIds: ids, previousId: previous?.id }, signal: controller.signal,
      }));
    },
    onError: (err) => { if (!active.current?.signal.aborted) toast.apiError(err); },
    onSettled: () => { active.current = null; },
  });
  const blocked = impact.data?.items?.some((r) => r.status !== 'ready');
  const update = useMutation({
    mutationFn: async () => unwrapVoid(await changeRetentionBindings({
      path: { id: policy.id }, body: { action, repoIds: ids, previousId: previous?.id },
    })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: libraryKey });
      for (const id of ids) void qc.invalidateQueries({ queryKey: ['repository', id, 'retention'] });
      close();
    },
    onError: (err) => {
      toast.apiError(err);
      void qc.invalidateQueries({ queryKey: libraryKey });
    },
  });
  const title = previous ? t('library.upgrade', { version: policy.version }) : t(action === 'attach' ? 'library.attach' : 'library.detach');
  const visible = repos.filter((r) => r.name.toLowerCase().includes(filter.toLowerCase()));
  return <Modal open size="lg" title={title} description={t('library.bindHint')}
    onOpenChange={(open) => { if (!open && !update.isPending) close(); }}>
    <div className="space-y-3">
      <div className="break-words text-sm font-medium">{policy.name} {previous && <>v{previous.version} → </>}v{policy.version}</div>
      {(previous ? [previous, policy] : [policy]).map((d) => <p className={muted} key={d.id}>
        v{d.version} · {d.pathPrefix || t('library.all')} · {d.protectOnly ? t('library.protect')
          : t(d.keepLatest && d.maxAgeDays ? 'library.summary' : d.keepLatest ? 'library.countOnly' : 'library.ageOnly', { keep: d.keepLatest, age: d.maxAgeDays })}
      </p>)}
      {action === 'detach' && <p className="text-xs text-[var(--status-warning-text)]">{t('library.removeHint')}</p>}
      <TextInput value={filter} onChange={setFilter} inputLabel={t('library.filterRepos')} placeholder={t('library.filterRepos')} clearable />
      <div className="max-h-64 divide-y divide-[var(--border-subtle)] overflow-y-auto">
        {visible.map((r) => <div key={r.id} className="py-2">
          <AppSwitch label={r.name} description={r.format} checked={ids.includes(r.id)}
            disabled={update.isPending || impact.isPending || (!ids.includes(r.id) && ids.length >= 100)}
            onCheckedChange={(on) => { impact.reset(); setIds((old) => on ? [...old, r.id] : old.filter((id) => id !== r.id)); }} />
        </div>)}
        {!visible.length && <p className={muted}>{t('library.noTargets')}</p>}
      </div>
      {impact.data?.items && <BindingImpact rows={impact.data.items} repos={repos} />}
      {!impact.data && ids.length > 0 && <p className="max-h-24 overflow-y-auto break-words text-xs">{repos.filter((r) => ids.includes(r.id)).map((r) => r.name).join(' · ')}</p>}
      <div className="flex flex-wrap justify-end gap-2">
        <Button size="sm" variant="secondary" disabled={update.isPending || impact.isPending || !ids.length}
          onClick={() => impact.mutate()}>{t(impact.isPending ? 'impact.checking' : 'impact.check')}</Button>
        <Button size="sm" variant="secondary" disabled={update.isPending} onClick={close}>{t('common.cancel')}</Button>
        <Button size="sm" variant={action === 'detach' ? 'danger' : 'primary'} disabled={!ids.length || update.isPending || impact.isPending || blocked}
          onClick={() => update.mutate()}>{title} ({ids.length})</Button>
      </div>
    </div>
  </Modal>;
}

export function RetentionLibraryPage() {
  const { t } = useI18n();
  const [params] = useSearchParams();
  const [editor, setEditor] = useState<Editor>();
  const [filter, setFilter] = useState('');
  const repos = useRepositoryDirectory();
  const library = useQuery({ queryKey: libraryKey, queryFn: async () => unwrap(await listRetentionDefinitions()) });
  const definitions = library.data?.items ?? [];
  const hosted = (repos.data?.items ?? []).filter((r) => r.type === 'hosted');
  const focus = hosted.find((r) => r.id === params.get('repo'));
  const latest = new Map<string, RetentionDefinition>();
  const bound = new Map<string, Set<string>>();
  for (const def of definitions) {
    if ((latest.get(def.name)?.version ?? 0) < def.version) latest.set(def.name, def);
    const ids = bound.get(def.name) ?? new Set<string>();
    for (const id of def.repoIds ?? []) ids.add(id);
    bound.set(def.name, ids);
  }
  const listed = definitions.filter((d) => (d.name + ' ' + d.pathPrefix).toLowerCase().includes(filter.toLowerCase()));
  const bind = (binding: Binding) => setEditor({ kind: 'bind', binding });
  const close = () => setEditor(undefined);
  const newButton = <Button size="sm" onClick={() => setEditor({ kind: 'publish' })}>
    <Plus className="size-4" />{t('library.new')}
  </Button>;
  function targets({ action, policy, previous }: Binding) {
    return hosted.filter((r) => previous ? previous.repoIds?.includes(r.id) : action === 'detach'
      ? policy.repoIds?.includes(r.id) : !bound.get(policy.name)?.has(r.id));
  }
  return <div>
    <PageHeader title={t('nav.retention')} subtitle={t('library.subtitle')} actions={newButton} />
    {focus && <div className="border-b border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-6 py-2">
      <Link className={link} to={`/repositories/${focus.id}?tab=retention`}>{focus.name} · {t('repoDetail.tabRetention')} <ArrowUpRight className="size-3" /></Link>
    </div>}
    {library.isError || repos.isError ? <ErrorState error={library.error ?? repos.error} onRetry={() => { void library.refetch(); void repos.refetch(); }} />
      : library.isLoading || repos.isLoading ? <p className="p-6 text-xs">{t('common.loading')}</p>
      : !definitions.length ? <EmptyState icon={<Archive className="size-4" />} title={t('library.empty')} description={t('library.emptyHint')} />
      : <>
        <div className="max-w-md px-6 py-3">
          <TextInput value={filter} onChange={setFilter} inputLabel={t('library.filter')} placeholder={t('library.filter')}
            leftIcon={<Search className="size-3.5" />} clearable />
        </div>
        {!listed.length && <EmptyState compact title={t('library.noMatches')} />}
        <div aria-live="polite">
        {listed.map((d) => {
          const current = latest.get(d.name);
          const assigned = hosted.filter((r) => d.repoIds?.includes(r.id));
          return <section key={d.id} className="flex flex-wrap items-start justify-between gap-3 border-t border-[var(--border-subtle)] px-6 py-4">
            <div className="min-w-0 flex-1 basis-80 space-y-2">
              <div className="flex flex-wrap items-center gap-2">
                {d.protectOnly ? <ShieldCheck className="size-4" /> : <Archive className="size-4" />}
                <h2 className="break-all text-sm font-semibold">{d.name}</h2>
                <StatusBadge tone="neutral">v{d.version}</StatusBadge>
                <code className="break-all text-xs">{d.pathPrefix || t('library.all')}</code>
              </div>
              <p className={muted}>{d.protectOnly ? t('library.protect') : t(d.keepLatest && d.maxAgeDays ? 'library.summary' : d.keepLatest ? 'library.countOnly' : 'library.ageOnly', { keep: d.keepLatest, age: d.maxAgeDays })}</p>
              <div className="flex flex-wrap gap-3">
                {assigned.map((r) => <Link key={r.id} className={link} to={`/repositories/${r.id}?tab=retention`}>{r.name}<ArrowUpRight className="size-3" /></Link>)}
                {!assigned.length && <span className={muted}>{t('library.unbound')}</span>}
              </div>
            </div>
            <div className="flex flex-wrap gap-2">
              {current === d && <Button size="sm" variant="ghost" onClick={() => setEditor({ kind: 'publish', source: d })}>{t('library.revise')}</Button>}
              {current && current !== d && assigned.length > 0 && <Button size="sm" variant="secondary"
                onClick={() => bind({ policy: current, previous: d, action: 'attach' })}>{t('library.upgrade', { version: current.version })}</Button>}
              {assigned.length > 0 && <Button size="sm" variant="ghost" onClick={() => bind({ policy: d, action: 'detach' })}>{t('library.detach')}</Button>}
              <Button size="sm" variant="secondary" onClick={() => bind({ policy: d, action: 'attach' })}>{t('library.attach')}</Button>
            </div>
          </section>;
        })}
        </div>
      </>}
    {editor?.kind === 'publish' && <PublishForm source={editor.source} close={close} />}
    {editor?.kind === 'bind' && <BindingForm binding={editor.binding} repos={targets(editor.binding)} focus={focus?.id ?? ''} close={close} />}
  </div>;
}
