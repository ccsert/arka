import type { ReactNode } from 'react';

export interface SegmentedOption<T extends string> {
  value: T;
  label: string;
  dotColor?: string;
  icon?: ReactNode;
}

export function SegmentedControl<T extends string>({
  value,
  onChange,
  options,
  className = '',
}: {
  value: T;
  onChange: (value: T) => void;
  options: readonly SegmentedOption<T>[];
  className?: string;
}) {
  return (
    <div
      className={`inline-flex max-w-full flex-wrap items-center gap-0.5 rounded-md border p-0.5 ${className}`}
      style={{
        backgroundColor: 'var(--bg-subtle)',
        borderColor: 'var(--border-subtle)',
      }}
    >
      {options.map((opt) => {
        const active = value === opt.value;
        return (
          <button
            key={opt.value}
            type="button"
            onClick={() => onChange(opt.value)}
            aria-pressed={active}
            className={`inline-flex h-6.5 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-[5px] px-2.5 text-xs font-medium transition-[background-color,color,box-shadow,transform] duration-100 active:scale-[0.985] ${
              active
                ? 'bg-[var(--bg-elevated)] text-[var(--text-primary)]'
                : 'bg-transparent text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]'
            }`}
            style={{
              boxShadow: active ? 'var(--shadow-segment)' : undefined,
            }}
          >
            {opt.dotColor && (
              <span
                className="h-1.5 w-1.5 shrink-0 rounded-full"
                style={{ backgroundColor: opt.dotColor }}
              />
            )}
            {opt.icon && (
              <span
                className="inline-flex shrink-0 items-center"
                style={{ color: active ? 'var(--accent)' : undefined }}
              >
                {opt.icon}
              </span>
            )}
            <span>{opt.label}</span>
          </button>
        );
      })}
    </div>
  );
}
