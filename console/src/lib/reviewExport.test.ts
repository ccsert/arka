import { expect, it } from 'vitest';
import { collectReviewCsv, reviewCsv } from './reviewExport';

it('quotes arbitrary paths and neutralizes formulas in inventory exports', () => {
  const row = { repoName: 'a', repoId: 'b', sha256: 'd', holdRevision: 0, held: false, sizeBytes: 1, updatedAt: 'date' };
  const csv = reviewCsv(['=1+2', ' \t@sum', '-2', '+2', '正常,"line"\nnext'].map((path) => ({ ...row, path })));
  expect(csv.startsWith('\uFEFFrepoName,path')).toBe(true);
  for (const value of ['=1+2', ' \t@sum', '-2', '+2']) expect(csv).toContain('"\'' + value + '"');
  expect(csv).toContain('"正常,""line""\nnext"');
});

it('downloads complete pages in order with a single header', async () => {
  const row = { repoName: 'a', repoId: 'b', sha256: 's', path: 'file', holdRevision: 0, held: false, sizeBytes: 1, updatedAt: 'date' };
  const controller = new AbortController();
  const counts: number[] = [];
  const read = async (offset: number, limit: number) => ({
    total: 1001, revision: 'a', items: Array.from({ length: Math.min(limit, 1001 - offset) }, (_, i) => ({ ...row, path: String(i + offset) })),
  });
  const blob = await collectReviewCsv(1001, read, (n) => counts.push(n), controller.signal);
  const text = await blob?.text();
  expect(text?.match(/repoName,path/g)).toHaveLength(1);
  expect(text?.trim().split('\r\n')).toHaveLength(1002);
  expect(counts).toEqual([1000, 1001]);
  const changed = async (offset: number, limit: number) => ({ ...await read(offset, limit), revision: String(offset) });
  expect(await collectReviewCsv(1001, changed, () => {}, controller.signal)).toBeUndefined();
  expect(await collectReviewCsv(1002, read, () => {}, controller.signal)).toBeUndefined();
  expect(await collectReviewCsv(1001, read, () => controller.abort(), controller.signal)).toBeUndefined();
});
