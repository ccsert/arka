import type { ReviewedAsset } from '../client/types.gen';

function cell(value: unknown) {
  const text = String(value ?? '');
  // Quotes protect delimiters, while an apostrophe prevents spreadsheet formulas.
  return '"' + (/^[\s\u0000-\u001f]*[=+@-]/.test(text) ? "'" : '') + text.replaceAll('"', '""') + '"';
}

export function reviewCsv(rows: ReviewedAsset[]) {
  const columns = ['repoName', 'path', 'sha256', 'sizeBytes', 'updatedAt', 'lastDownloadedAt', 'held', 'heldUntil', 'copies'] as const;
  return '\uFEFF' + [columns.join(','), ...rows.map((row) => columns.map((key) => cell(row[key])).join(','))].join('\r\n') + '\r\n';
}

export function exportReview(rows: ReviewedAsset[]) {
  const href = URL.createObjectURL(new Blob([reviewCsv(rows)], { type: 'text/csv;charset=utf-8' }));
  const anchor = document.createElement('a');
  anchor.href = href;
  anchor.download = 'arka-assets.csv';
  anchor.click();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
}
