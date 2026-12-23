import { expect, it } from 'vitest';
import { maxSelection, readPresets, toggleRows } from './reviewSelection';

const row = { repoName: 'example', repoId: 'r', path: 'abc', sha256: 'sha', holdRevision: 0, held: false, sizeBytes: 8, updatedAt: 'date' };

it('toggles a page independently, without losing other pages or duplicating paths', () => {
  const other = { ...row, repoId: 'another' };
  const next = { ...row, path: 'def' };
  expect(toggleRows([other, row], [row, next])).toEqual([other, row, next]);
  expect(toggleRows([other, row, next], [row, next])).toEqual([other]);
  const replaced = { ...row, sha256: 'new', holdRevision: 3 };
  expect(toggleRows([row], [replaced])).toEqual([replaced]);
});

it('rejects an oversized page as a unit and still allows deselection at the limit', () => {
  const full = Array.from({ length: maxSelection }, (_, i) => ({ ...row, path: String(i) }));
  expect(toggleRows(full, [row])).toBeNull();
  expect(toggleRows(full, full.slice(0, 20))).toHaveLength(maxSelection - 20);
});

it('ignores broken and unknown saved filters', () => {
  const preset = { name: 'one', view: 'idle', duration: '30', size: '10', search: 'ci/', repo: 'all' };
  expect(readPresets('invalid')).toEqual([]);
  expect(readPresets(JSON.stringify([null, 1, { ...preset, duration: '-1' }, { ...preset, view: 'new' }, preset]))).toEqual([preset]);
});
