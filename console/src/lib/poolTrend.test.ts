import { expect, test } from 'vitest';
import type { PoolUsageDay } from '../client/types.gen';
import { poolTrend } from './poolTrend';

const day = (date: string, n: number, sampled = true): PoolUsageDay => ({
  day: date, sampledAt: sampled ? date + 'T12:00:00Z' : undefined,
  registeredBytes: n, logicalBytes: n * 2, removedBytes: 10, removedFiles: 1,
  restoredBytes: 0, restoredFiles: 0, collectedBlobs: 0, collectedBytes: 0,
});

test('UTC ranges count receipts independently of capacity observations', () => {
  const history = [day('2026-12-24', 80), day('2026-12-25', 12), day('2026-12-29', 0, false), day('2026-12-31', 7)];
  const result = poolTrend(history, '2027-01-01T06:00:00+08:00', 7);
  expect(result.points).toHaveLength(7);
  expect(result.points[0]?.day).toBe('2026-12-25');
  expect(result.points[1]?.record).toBeUndefined();
  expect(result.samples).toHaveLength(2);
  expect(result.delta).toBe(-5);
  expect(result.totals.removed).toBe(30);
  expect(result.peak).toBe(24);
});

test('one sample does not imply growth from zero', () => {
  const result = poolTrend([day('2026-12-22', 55)], '2026-12-22T09:00:00Z', 30);
  expect(result.delta).toBeUndefined();
  expect(result.totals.collected).toBe(0);
});
