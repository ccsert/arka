import type { PoolUsageDay } from '../client/types.gen';

export function poolTrend(history: PoolUsageDay[], measuredAt: string, days: number) {
  const today = Date.parse(new Date(measuredAt).toISOString().slice(0, 10) + 'T00:00:00Z');
  const byDay = new Map(history.map((item) => [item.day, item]));
  const points = Array.from({ length: days }, (_, i) => {
    const day = new Date(today - (days - 1 - i) * 86_400_000).toISOString().slice(0, 10);
    return { day, record: byDay.get(day) };
  });
  const records = points.flatMap(({ record }) => record ? [record] : []);
  const samples = records.filter((record) => record.sampledAt);
  const first = samples[0];
  const last = samples.at(-1);
  const delta = first && last && first !== last ? last.registeredBytes - first.registeredBytes : undefined;
  const peak = Math.max(1, ...samples.flatMap((r) => [r.logicalBytes, r.registeredBytes]));
  const totals = records.reduce((sum, r) => ({
    removed: sum.removed + r.removedBytes, restored: sum.restored + r.restoredBytes,
    collected: sum.collected + r.collectedBytes, removedFiles: sum.removedFiles + r.removedFiles,
    restoredFiles: sum.restoredFiles + r.restoredFiles, collectedBlobs: sum.collectedBlobs + r.collectedBlobs,
  }), { removed: 0, restored: 0, collected: 0, removedFiles: 0, restoredFiles: 0, collectedBlobs: 0 });
  return { points, records, samples, first, last, delta, peak, totals };
}
