import { lazy, Suspense, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Expand, List, Network, Shrink } from 'lucide-react';
import type { ReferenceGraph, ReferenceTopology } from '../../client/types.gen';
import { getAssetDependencies } from '../../client/sdk.gen';
import { formatBytes, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { Button } from '../ui/Button';
import { CopyButton } from '../ui/CopyButton';
import { ErrorState } from '../ui/ErrorState';
import { TextInput } from '../ui/Input';
import { Modal } from '../ui/Modal';
import { StatusBadge } from '../ui/StatusBadge';
import { icons, useNodeLabels } from './labels';
import { inventory, layoutInput, maxVisible, neighborhood, shared } from './model';

const Canvas = lazy(() => import('./DependencyCanvas'));
const muted = 'text-xs leading-5 text-[var(--text-secondary)]';
type Source = { id: string; subject: string; name: string; digest?: string };
type Props = { source?: Source; graph?: ReferenceGraph; direct?: ReferenceTopology };

export function DependencyExplorer({ source, graph, direct }: Props) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const [wide, expand] = useState(false);
  const query = useQuery({
    queryKey: ['repository', source?.id, 'dependencies', source?.subject, source?.name, source?.digest],
    enabled: open && !!source, retry: false, gcTime: 0, refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      if (!source) throw new Error(t('dag.unavailable'));
      const { id, name, subject, digest } = source;
      const result = unwrap(await getAssetDependencies({ path: { id }, query: { subject, name }, signal }));
      if (digest && result.topology?.items?.[0] && result.topology.items[0].digest !== digest) throw new Error(t('dag.stale'));
      return result;
    },
  });
  const report = graph ?? query.data;
  const topology = direct ?? report?.topology;
  if (!source && !topology?.items?.length) return null;
  return <>
    <Button type="button" size="sm" variant="secondary" onClick={() => setOpen(true)}>
      <Network size={14} />{t('dag.title')}
    </Button>
    {open && <Modal open onOpenChange={setOpen} title={t('dag.title')} size={wide ? 'canvas' : 'wide'}>
      {query.isError ? <ErrorState compact error={query.error} onRetry={() => void query.refetch()} />
        : source && query.isFetching ? <p role="status" className={muted}>{t('common.loading')}</p>
        : !topology?.items?.length ? <p role="alert" className={muted}>{t('dag.unavailable')}</p>
        : <Explorer topology={topology} report={report} wide={wide} expand={() => expand(!wide)} />}
    </Modal>}
  </>;
}

function Explorer({ topology, report, wide, expand }: {
  topology: ReferenceTopology; report?: ReferenceGraph; wide: boolean; expand: () => void;
}) {
  const { t } = useI18n();
  const { nodes, links } = useMemo(() => inventory(topology), [topology]);
  const [selected, choose] = useState(() => nodes.find((n) => n.missing)?.id ?? nodes.find((n) => n.kind === 'index')?.id ?? 0);
  const [compact] = useState(() => window.innerWidth < 768);
  const [list, setList] = useState(compact);
  const tags = nodes.filter((n) => n.kind === 'tag');
  const [focus, setFocus] = useState<number | undefined>(() => nodes.length > maxVisible || compact ? selected : undefined);
  const [filter, setFilter] = useState('');
  const [onlyShared, setShared] = useState(false);
  const { title, short, kind } = useNodeLabels();
  const item = nodes[selected]!;
  const visible = useMemo(() => neighborhood(nodes, focus ?? 0, focus != null), [nodes, focus]);
  const input = useMemo(() => layoutInput(visible, links, compact), [visible, links, compact]);
  const select = (id: number) => {
    choose(id);
    if ((compact && list) || !visible.some((node) => node.id === id)) setFocus(id);
  };
  const search = filter.trim().toLowerCase();
  const rows = nodes.filter((node) => (!onlyShared || shared(node)) &&
    [title(node), kind(node), node.digest, node.mediaType].some((value) => value?.toLowerCase().includes(search)));
  const Icon = icons[item.kind];
  return <div className="space-y-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className={'min-w-0 ' + muted}>
        {!!tags.length && <h3 className="max-w-xl truncate text-sm font-semibold text-[var(--text-primary)]" title={tags[0]?.label}>
          {tags.length === 1 ? tags[0]?.label : t('dag.tags', { count: tags.length })}
        </h3>}
        {report ? <p>{t('graph.totals', { manifests: report.manifests, layers: report.layers, blobs: report.blobs, referrers: report.referrers })}</p>
          : <p>{t('dag.direct')}</p>}
        {report && !report.complete && <p role="alert" className="break-all text-[var(--status-warning-text)]">{report.missing
          ? t('graph.missing', { count: report.missing, digest: report.firstMissing ?? '' }) : t('graph.incomplete')}</p>}
        {topology.truncated && <p className="text-[var(--status-warning-text)]">{t('dag.truncated', { count: nodes.length })}</p>}
      </div>
      <div className="flex gap-1">
        <Button size="sm" variant={list ? 'ghost' : 'secondary'} aria-pressed={!list} onClick={() => setList(false)}><Network size={14} />{t('dag.map')}</Button>
        <Button size="sm" variant={list ? 'secondary' : 'ghost'} aria-pressed={list} onClick={() => setList(true)}><List size={14} />{t('dag.list')}</Button>
        <Button size="sm" className="hidden md:inline-flex" variant="ghost" aria-label={t(wide ? 'dag.shrink' : 'dag.expand')} title={t(wide ? 'dag.shrink' : 'dag.expand')} onClick={expand}>
          {wide ? <Shrink size={14} /> : <Expand size={14} />}
        </Button>
      </div>
    </div>
    <div className="grid min-w-0 overflow-hidden rounded-lg border border-[var(--border-strong)] md:grid-cols-[minmax(0,1fr)_264px]">
      <div className="min-w-0 overflow-hidden" style={{ height: compact ? 'clamp(220px, 36dvh, 360px)' : wide ? 'max(360px, calc(100dvh - 218px))' : 'clamp(340px, 61dvh, 700px)' }}>
        {list ? <div className="flex h-full flex-col">
          <div className="flex flex-wrap items-center gap-2 border-b border-[var(--border-subtle)] p-2">
            <div className="min-w-0 flex-1 basis-36"><TextInput inputLabel={t('dag.search')} placeholder={t('dag.search')} value={filter} onChange={setFilter} clearable /></div>
            <Button size="sm" variant={onlyShared ? 'primary' : 'secondary'} aria-pressed={onlyShared} onClick={() => setShared(!onlyShared)}>{t('dag.shared')}</Button>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto">
            {rows.map((node) => <Button key={node.id} variant="ghost" aria-pressed={selected === node.id} onClick={() => select(node.id)}
              className="w-full border-b border-[var(--border-subtle)]" style={{ height: 44, borderRadius: 0, backgroundColor: selected === node.id ? 'var(--accent-soft)' : undefined }}>
              <span className="min-w-0 flex-1 truncate text-left" title={title(node)}>{title(node)}</span>
              {node.missing ? <StatusBadge tone="danger">{t('dag.missing')}</StatusBadge>
                : shared(node) && <StatusBadge tone="info">{t('dag.shared')}</StatusBadge>}
              <code className="text-[11px]">{short(node).slice(0, compact ? 7 : 12)}</code>
              <span className="hidden w-20 text-right text-xs sm:block">{node.sizeBytes != null && formatBytes(node.sizeBytes)}</span>
            </Button>)}
            {!rows.length && <p className="p-4 text-xs">{t('dag.empty')}</p>}
          </div>
        </div> : <Suspense fallback={<p className="p-4 text-xs">{t('dag.layout')}</p>}>
          <Canvas key={String(wide)} input={input} nodes={nodes} selected={selected} select={select} showList={() => setList(true)} />
        </Suspense>}
      </div>
      <aside className="min-w-0 space-y-3 overflow-y-auto border-t border-[var(--border-subtle)] p-4 md:h-0 md:min-h-full md:border-t-0 md:border-l">
        <div className="flex items-center gap-2 text-sm font-semibold"><Icon size={16} />{kind(item)}
          {item.missing ? <StatusBadge tone="danger">{t('dag.missing')}</StatusBadge> : shared(item) && <StatusBadge tone="info">{t('dag.shared')}</StatusBadge>}
        </div>
        {item.label && <p className="break-all text-sm font-medium">{item.label}</p>}
        {item.sizeBytes != null && <p className="text-xs tabular-nums">{formatBytes(item.sizeBytes)}</p>}
        <div>
          <div className="flex items-center justify-between"><span className={muted}>{t('dag.digest')}</span><CopyButton value={item.digest} /></div>
          <code className="block select-all break-all text-[11px] leading-4">{item.digest}</code>
        </div>
        {item.mediaType && <p className={'break-all ' + muted}>{item.mediaType}</p>}
        {!!item.sharedRepositories && <p className={muted}>{t('dag.otherRepos', { count: item.sharedRepositories })}</p>}
        {item.kind === 'attachment' && <p className={muted}>{t('graph.evidence')}</p>}
        <div className="flex flex-wrap gap-1">
          <Button size="sm" variant="secondary" onClick={() => { setFocus(item.id); setList(false); }}>{t('dag.focus')}</Button>
          {focus != null && <Button size="sm" variant="ghost" onClick={() => { setFocus(undefined); choose(0); setList(false); }}>{t('dag.reset')}</Button>}
        </div>
        {(['parents', 'children'] as const).map((side) => item[side].length > 0 && <div key={side} className="border-t border-[var(--border-subtle)] pt-2">
          <h4 className={muted}>{t(side === 'parents' ? 'dag.parents' : 'dag.children', { count: item[side].length })}</h4>
          {item[side].map((id) => {
            const node = nodes[id]!;
            return <Button key={id} size="sm" variant="ghost" className="w-full" onClick={() => select(id)}>
              <span className="min-w-0 flex-1 truncate text-left">{title(node)}</span><code className="text-[10px]">{short(node).slice(0, 8)}</code>
            </Button>;
          })}
        </div>)}
      </aside>
    </div>
    <p className={muted}>{!list && visible.length < nodes.length
      ? t('dag.subset', { count: visible.length, total: nodes.length, limit: maxVisible }) : t('dag.legend')}</p>
  </div>;
}
