export function TableSkeleton({
  rows = 5,
  columns = 5,
}: {
  rows?: number;
  columns?: number;
}) {
  return (
    <>
      {Array.from({ length: rows }).map((_, rIdx) => (
        <tr key={rIdx} style={{ borderColor: 'var(--border-subtle)' }}>
          {Array.from({ length: columns }).map((__, cIdx) => (
            <td key={cIdx} className="px-4 py-3 first:px-6 last:px-6">
              <div
                className="h-3.5 animate-pulse rounded"
                style={{
                  backgroundColor: 'var(--bg-active)',
                  width: cIdx === 0 ? '68%' : cIdx === columns - 1 ? '44%' : '56%',
                }}
              />
            </td>
          ))}
        </tr>
      ))}
    </>
  );
}

export function ListSkeleton({ rows = 4 }: { rows?: number }) {
  return (
    <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
      {Array.from({ length: rows }).map((_, idx) => (
        <div key={idx} className="flex items-center justify-between gap-4 px-6 py-3.5">
          <div className="flex min-w-0 flex-1 items-center gap-3">
            <div className="h-4 w-4 animate-pulse rounded" style={{ backgroundColor: 'var(--bg-active)' }} />
            <div className="h-3.5 w-44 animate-pulse rounded" style={{ backgroundColor: 'var(--bg-active)' }} />
          </div>
          <div className="h-3.5 w-24 animate-pulse rounded" style={{ backgroundColor: 'var(--bg-active)' }} />
        </div>
      ))}
    </div>
  );
}
