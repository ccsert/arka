import type { AssetReviewList, ReviewedAsset } from '../client/types.gen';

function cell(value: unknown) {
  const text = String(value ?? '');
  // Quotes protect delimiters, while an apostrophe prevents spreadsheet formulas.
  return '"' + (/^[\s\u0000-\u001f]*[=+@-]/.test(text) ? "'" : '') + text.replaceAll('"', '""') + '"';
}

export function reviewCsv(rows: ReviewedAsset[], header = true) {
  const columns = ['repoName', 'path', 'sha256', 'sizeBytes', 'updatedAt', 'lastDownloadedAt', 'held', 'heldUntil', 'copies'] as const;
  const body = rows.map((row) => columns.map((key) => cell(row[key])).join(',') + '\r\n').join('');
  return (header ? '\uFEFF' + columns.join(',') + '\r\n' : '') + body;
}

export function exportReview(rows: ReviewedAsset[]) {
  downloadReview(new Blob([reviewCsv(rows)], { type: 'text/csv;charset=utf-8' }));
}

export function downloadReview(blob: Blob) {
  const href = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = href;
  anchor.download = 'arka-assets.csv';
  anchor.click();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
}

// Build the download only after the entire result passes the same revision,
// row count and page length checks. Keep encoded chunks instead of JSON rows.
export async function collectReviewCsv(
  total: number, read: (offset: number, limit: number) => Promise<AssetReviewList>,
  progress: (count: number) => void, signal: AbortSignal,
) {
  const parts: Blob[] = [];
  const limit = 1000;
  let revision: string | undefined;
  for (let offset = 0; offset < total; offset += limit) {
    if (signal.aborted) return;
    const page = await read(offset, limit);
    if (signal.aborted) return;
    const rows = page.items ?? [];
    if (page.total !== total || rows.length !== Math.min(limit, total - offset) ||
        !page.revision || (revision && revision !== page.revision)) return;
    revision = page.revision;
    parts.push(new Blob([reviewCsv(rows, !offset)]));
    progress(offset + rows.length);
  }
  return new Blob(parts, { type: 'text/csv;charset=utf-8' });
}
