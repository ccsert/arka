import type { ReferenceLink, ReferenceNode, ReferenceTopology } from '../../client/types.gen';
import type { ElkNode, ElkExtendedEdge } from 'elkjs/lib/elk-api';

export const width = 176;
export const height = 66;
export const maxVisible = 32;
export type Vertex = ReferenceNode & { id: number; parents: number[]; children: number[] };

export function inventory(topology: ReferenceTopology) {
  const nodes: Vertex[] = (topology.items ?? []).map((item, id) => ({ ...item, id, parents: [], children: [] }));
  const links = (topology.links ?? []).filter(({ source, target }) => {
    const from = nodes[source], to = nodes[target];
    if (!from || !to || from.children.includes(target)) return false;
    from.children.push(target);
    to.parents.push(source);
    return true;
  });
  return { nodes, links };
}

export function shared(node: Vertex) {
  return (node.sharedRepositories ?? 0) > 0 || node.parents.length > 1;
}

// A bounded neighborhood controls the rendered subgraph only. The list and
// inspector keep the entire inventory and allow navigation to hidden nodes.
export function neighborhood(nodes: Vertex[], center: number, local: boolean) {
  if (!local && nodes.length <= maxVisible) return nodes;
  const seen = new Set<number>([center]);
  for (const id of seen) {
    const node = nodes[id];
    if (!node || (local && id !== center)) continue;
    for (const next of [...node.parents, ...node.children]) {
      if (seen.size >= maxVisible) break;
      seen.add(next);
    }
  }
  return nodes.filter((n) => seen.has(n.id));
}

export function layoutInput(nodes: Vertex[], links: ReferenceLink[], vertical: boolean): ElkNode {
  const visible = new Set(nodes.map((node) => node.id));
  return {
    id: 'root',
    layoutOptions: {
      'elk.algorithm': 'layered',
      'elk.direction': vertical ? 'DOWN' : 'RIGHT',
      'elk.edgeRouting': 'ORTHOGONAL',
      'elk.layered.crossingMinimization.strategy': 'LAYER_SWEEP',
      'elk.layered.nodePlacement.strategy': 'NETWORK_SIMPLEX',
      'elk.layered.spacing.nodeNodeBetweenLayers': '56',
      'elk.spacing.nodeNode': '22',
      'elk.spacing.edgeNode': '16',
      'elk.layered.mergeEdges': 'false',
    },
    children: nodes.map(({ id }) => ({ id: String(id), width, height })),
    edges: links.filter(({ source, target }) => visible.has(source) && visible.has(target))
      .map(({ source, target }) => ({
        id: 'link-' + source + '-' + target, sources: [String(source)], targets: [String(target)],
      })),
  };
}

// React Flow draws ELK's exact routed sections, including all bend points.
export function routedPath(edge: ElkExtendedEdge) {
  if (!edge.sections?.length) throw new Error('Missing routed edge');
  return edge.sections.map(({ startPoint, endPoint, bendPoints }) =>
    'M' + [startPoint, ...bendPoints ?? [], endPoint].map(({ x, y }) => x + ',' + y).join(' L')).join(' ');
}
