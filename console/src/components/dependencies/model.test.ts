import { describe, expect, it } from 'vitest';
import ELK from 'elkjs/lib/elk.bundled';
import type { ReferenceLink, ReferenceNode } from '../../client/types.gen';
import { height, inventory, layoutInput, maxVisible, neighborhood, routedPath, shared, width } from './model';

function fixture(count: number, links: ReferenceLink[]) {
  const items: ReferenceNode[] = Array.from({ length: count }, (_, i) => ({ kind: 'manifest', digest: String(i) }));
  return inventory({ items, links, total: count, truncated: false });
}

describe('Dependency explorer', () => {
  it('keeps both paths to a shared object without duplicating references', () => {
    const { nodes, links } = fixture(4, [
      { source: 0, target: 1 }, { source: 0, target: 2 }, { source: 1, target: 3 },
      { source: 2, target: 3 }, { source: 2, target: 3 }, { source: 2, target: 5 },
    ]);
    expect(links).toHaveLength(4);
    expect(nodes[3]?.parents).toEqual([1, 2]);
    expect(shared(nodes[3]!)).toBe(true);
    expect(shared(nodes[1]!)).toBe(false);
    expect(shared({ ...nodes[1]!, sharedRepositories: 1 })).toBe(true);
    expect(neighborhood(nodes, 3, true).map((n) => n.id)).toEqual([1, 2, 3]);
  });

  it('bounds a large cyclic view and can focus a previously hidden object', () => {
    const { nodes, links } = fixture(200, Array.from({ length: 200 }, (_, i) => ({ source: i, target: (i + 1) % 200 })));
    expect(neighborhood(nodes, 0, false)).toHaveLength(maxVisible);
    const local = neighborhood(nodes, 100, true);
    expect(local.map((n) => n.id)).toEqual([99, 100, 101]);
    expect(layoutInput(local, links, false).edges).toHaveLength(2);
    expect(nodes).toHaveLength(200);
  });

  it.each([false, true])('routes a multi-platform index with shared layers and an attachment (vertical %s)', async (vertical) => {
    const { nodes, links } = fixture(10, [[0, 1], [1, 2], [1, 3], [1, 4], [2, 5], [2, 6], [3, 6], [3, 7], [4, 8], [4, 9]]
      .map(([source, target]) => ({ source: source!, target: target! })));
    const layout = await new ELK().layout(layoutInput(nodes, links, vertical));
    const tiles = layout.children ?? [];
    expect(tiles).toHaveLength(10);
    for (const a of tiles) for (const b of tiles) {
      if (a !== b) expect(Math.abs(a.x! - b.x!) >= width || Math.abs(a.y! - b.y!) >= height).toBe(true);
    }
    expect(layout.edges).toHaveLength(10);
    const segments = layout.edges!.flatMap((edge) => {
      expect(routedPath(edge)).toMatch(/^M[0-9,.]+ L/);
      const section = edge.sections![0]!;
      const points = [section.startPoint, ...section.bendPoints ?? [], section.endPoint];
      return points.slice(1).map((b, i) => {
        const a = points[i]!;
        expect(a.x === b.x || a.y === b.y).toBe(true);
        return { x1: Math.min(a.x, b.x), x2: Math.max(a.x, b.x), y1: Math.min(a.y, b.y), y2: Math.max(a.y, b.y) };
      });
    });
    for (const h of segments.filter((s) => s.y1 === s.y2)) {
      for (const v of segments.filter((s) => s.x1 === s.x2)) {
        expect(h.x1 < v.x1 && v.x1 < h.x2 && v.y1 < h.y1 && h.y1 < v.y2).toBe(false);
      }
    }
  });
});
