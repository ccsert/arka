import type { ReviewedAsset, ReviewAssetsData } from '../client/types.gen';

export type ReviewFilter = Omit<ReviewAssetsData['query'], 'includeRevision' | 'limit' | 'offset'>;
export const maxSelection = 100;
export const assetKey = (row: ReviewedAsset) => JSON.stringify([row.repoId, row.path, row.sha256, row.holdRevision]);
const pathKey = (row: ReviewedAsset) => JSON.stringify([row.repoId, row.path]);

// Replace a previously selected revision only when the refreshed row is
// explicitly checked. Revisiting a page never silently updates the selection.
export function toggleRows(selected: ReviewedAsset[], rows: ReviewedAsset[]) {
  const ids = new Set(selected.map(assetKey));
  const remove = rows.every((row) => ids.has(assetKey(row)));
  const paths = new Set(rows.map(pathKey));
  const retained = selected.filter((row) => !paths.has(pathKey(row)));
  if (remove) return retained;
  if (retained.length + rows.length > maxSelection) return null;
  return [...retained, ...rows];
}

export type ReviewPreset = {
  name: string; view: ReviewFilter['view']; repo: string; search: string; duration: string; size: string;
};
export const views = ['expiring', 'idle', 'duplicates', 'large'] as const;
export const durations = ['30', '60', '90', '180', '365'];
export const sizes = ['0', '10', '100', '500', '1024'];

export function readPresets(raw: string | null): ReviewPreset[] {
  if (!raw) return [];
  try {
    const list: unknown = JSON.parse(raw);
    if (!Array.isArray(list)) return [];
    return list.filter((v: Partial<ReviewPreset> | null): v is ReviewPreset =>
      !!v && typeof v.name === 'string' && !!v.name.trim() && v.name.length <= 64 &&
      !!v.view && views.includes(v.view) && typeof v.repo === 'string' && !!v.repo &&
      typeof v.search === 'string' && v.search.length <= 512 &&
      typeof v.duration === 'string' && durations.includes(v.duration) &&
      typeof v.size === 'string' && sizes.includes(v.size),
    );
  } catch { return []; }
}
