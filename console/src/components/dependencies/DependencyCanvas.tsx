import { useEffect, useState } from 'react';
import {
  Background, BaseEdge, Handle, MarkerType, Panel, Position, ReactFlow, useReactFlow,
  type Node, type NodeProps, type Edge, type EdgeProps,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import ELK, { type ElkNode } from 'elkjs/lib/elk-api';
import workerUrl from 'elkjs/lib/elk-worker.min.js?url';
import { Focus, Minus, Plus, Share2, TriangleAlert } from 'lucide-react';
import { Button } from '../ui/Button';
import { formatBytes } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { useTheme } from '../../lib/theme';
import { height, routedPath, shared, width, type Vertex } from './model';
import { icons, useNodeLabels } from './labels';

type Tile = Node<{ item: Vertex; active: boolean; choose: () => void }, 'tile'>;
type Route = Edge<{ path: string }, 'route'>;

function ObjectTile({ data: { item, active, choose } }: NodeProps<Tile>) {
  const { t } = useI18n();
  const { title, short } = useNodeLabels();
  const Icon = icons[item.kind];
  const tone = item.missing ? 'var(--status-danger-text)' : active ? 'var(--accent)' : 'var(--border-strong)';
  return <>
    <Handle type="target" position={Position.Left} style={{ opacity: 0 }} />
    <Button variant="ghost" aria-pressed={active} onClick={choose} title={title(item) + ' · ' + item.digest}
      className="nodrag nopan pointer-events-auto w-full cursor-pointer gap-2 rounded-lg border px-2.5 text-left"
      style={{ height, borderColor: tone, background: 'var(--bg-surface)', boxShadow: active ? '0 0 0 3px var(--accent-soft)' : undefined }}>
      <Icon size={16} className={active ? 'shrink-0 text-[var(--accent-text)]' : 'shrink-0 text-[var(--text-secondary)]'} />
      <span className="min-w-0 flex-1">
        <span className="flex items-center gap-1 text-[13px] font-semibold">
          <span className="truncate">{title(item)}</span>
          {item.missing ? <TriangleAlert size={13} aria-label={t('dag.missing')} className="shrink-0 text-[var(--status-danger-text)]" />
            : shared(item) && <Share2 size={12} aria-label={t('dag.shared')} className="shrink-0 text-[var(--accent-text)]" />}
        </span>
        <span className="mt-1 flex items-center justify-between gap-1 text-[11px] text-[var(--text-secondary)]">
          <code>{short(item).slice(0, 9)}</code>{item.sizeBytes != null && <span>{formatBytes(item.sizeBytes)}</span>}
        </span>
      </span>
    </Button>
    <Handle type="source" position={Position.Right} style={{ opacity: 0 }} />
  </>;
}

function RoutedEdge({ id, data, markerEnd, style }: EdgeProps<Route>) {
  return <BaseEdge id={id} path={data?.path ?? ''} markerEnd={markerEnd} style={style} />;
}
const nodeTypes = { tile: ObjectTile };
const edgeTypes = { route: RoutedEdge };

function Zoom() {
  const { zoomIn, zoomOut, fitView } = useReactFlow();
  const { t } = useI18n();
  return <Panel position="bottom-left" className="flex divide-x divide-[var(--border-subtle)] overflow-hidden rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] shadow-xs">
    <Button size="sm" variant="ghost" className="rounded-none" aria-label={t('dag.out')} title={t('dag.out')} onClick={() => void zoomOut()}><Minus size={14} /></Button>
    <Button size="sm" variant="ghost" className="rounded-none" aria-label={t('dag.in')} title={t('dag.in')} onClick={() => void zoomIn()}><Plus size={14} /></Button>
    <Button size="sm" variant="ghost" className="rounded-none" aria-label={t('dag.fit')} title={t('dag.fit')} onClick={() => void fitView({ padding: 0.12 })}><Focus size={14} /></Button>
  </Panel>;
}

type Props = {
  input: ElkNode; nodes: Vertex[]; selected: number; select: (id: number) => void; showList: () => void;
};

export default function DependencyCanvas({ input, nodes, selected, select, showList }: Props) {
  const { t } = useI18n();
  const { resolved } = useTheme();
  const [layout, setLayout] = useState<{ input: ElkNode; result?: ElkNode }>();
  useEffect(() => {
    let active = true;
    let elk: InstanceType<typeof ELK> | undefined;
    const fail = () => { if (active) setLayout({ input }); };
    const timer = window.setTimeout(() => { fail(); active = false; elk?.terminateWorker(); }, 12000);
    try {
      elk = new ELK({ algorithms: ['layered'], workerFactory: () => {
        const worker = new Worker(workerUrl);
        worker.addEventListener('error', fail);
        return worker;
      } });
      void elk.layout(input).then((result) => {
        if (!active) return;
        if (result.edges?.some((e) => !e.sections?.length)) return fail();
        setLayout({ input, result });
      }).catch(fail).finally(() => window.clearTimeout(timer));
    } catch { window.clearTimeout(timer); fail(); }
    return () => { active = false; window.clearTimeout(timer); elk?.terminateWorker(); };
  }, [input]);

  if (layout?.input !== input) return <p className="p-4 text-xs" role="status">{t('dag.layout')}</p>;
  if (!layout.result) return <div role="alert" className="p-4 text-xs">
    {t('dag.failed')} <Button variant="secondary" size="sm" onClick={showList}>{t('dag.list')}</Button>
  </div>;
  const tiles: Tile[] = (layout.result.children ?? []).map(({ id, x, y }) => ({
    id, type: 'tile', position: { x: x ?? 0, y: y ?? 0 }, width, height,
    data: { item: nodes[Number(id)]!, active: Number(id) === selected, choose: () => select(Number(id)) },
  }));
  const edges: Route[] = (layout.result.edges ?? []).map((edge) => {
    const source = edge.sources[0]!, target = edge.targets[0]!;
    const related = Number(source) === selected || Number(target) === selected;
    const color = nodes[Number(target)]?.missing ? 'var(--status-danger-text)' : related ? 'var(--accent)' : 'var(--text-muted)';
    return {
      id: edge.id, source, target, type: 'route', data: { path: routedPath(edge) },
      style: { stroke: color, strokeWidth: related ? 2 : 1.35, strokeDasharray: nodes[Number(target)]?.kind === 'attachment' ? '5 4' : undefined },
      markerEnd: { type: MarkerType.ArrowClosed, color, width: 14, height: 14 },
    };
  });
  return <ReactFlow<Tile, Route> nodes={tiles} edges={edges} nodeTypes={nodeTypes} edgeTypes={edgeTypes}
    colorMode={resolved} nodesDraggable={false} nodesConnectable={false} elementsSelectable={false}
    nodesFocusable={false} edgesFocusable={false} deleteKeyCode={null} minZoom={0.08} maxZoom={2}
    fitView fitViewOptions={{ padding: 0.12, maxZoom: 1.1 }} aria-label={t('dag.title')}
    style={{ background: 'var(--bg-subtle)' }}>
    <Background color="var(--border-strong)" gap={18} size={1} />
    <Zoom />
  </ReactFlow>;
}
