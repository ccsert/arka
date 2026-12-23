import { expect, it } from 'vitest';
import { reviewCsv } from './reviewExport';

it('quotes arbitrary paths and neutralizes formulas in inventory exports', () => {
  const row = { repoName: 'a', repoId: 'b', sha256: 'd', holdRevision: 0, held: false, sizeBytes: 1, updatedAt: 'date' };
  const csv = reviewCsv(['=1+2', ' \t@sum', '-2', '+2', '正常,"line"\nnext'].map((path) => ({ ...row, path })));
  expect(csv.startsWith('\uFEFFrepoName,path')).toBe(true);
  for (const value of ['=1+2', ' \t@sum', '-2', '+2']) expect(csv).toContain('"\'' + value + '"');
  expect(csv).toContain('"正常,""line""\nnext"');
});
