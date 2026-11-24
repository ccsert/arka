import { useState, type KeyboardEvent } from 'react';
import { Minus, Plus } from 'lucide-react';

interface NumberInputProps {
  label?: string;
  value: number;
  onChange: (value: number) => void;
  min?: number;
  max?: number;
  step?: number;
  unit?: string;
  disabled?: boolean;
  className?: string;
}

/**
 * Custom stepper NumberInput — completely replaces native browser number spinbuttons.
 */
export function NumberInput({
  label,
  value,
  onChange,
  min = 0,
  max = 999999,
  step = 1,
  unit,
  disabled,
  className = '',
}: NumberInputProps) {
  const [focused, setFocused] = useState(false);

  const clamp = (n: number) => Math.max(min, Math.min(max, n));

  const adjust = (delta: number) => {
    if (disabled) return;
    onChange(clamp(value + delta));
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowUp') {
      e.preventDefault();
      adjust(step);
    } else if (e.key === 'ArrowDown') {
      e.preventDefault();
      adjust(-step);
    }
  };

  return (
    <div className={className}>
      {label && (
        <label className="mb-1.5 block text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
          {label}
        </label>
      )}
      <div
        className="flex h-9 items-center overflow-hidden rounded-lg border transition-all"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: focused ? 'var(--accent)' : 'var(--border-strong)',
          boxShadow: focused ? '0 0 0 3px var(--accent-soft)' : 'var(--shadow-sm)',
          opacity: disabled ? 0.6 : 1,
        }}
      >
        <button
          type="button"
          disabled={disabled || value <= min}
          onClick={() => adjust(-step)}
          className="flex h-full w-8 shrink-0 items-center justify-center border-r transition-colors hover:bg-blue-500/10 disabled:opacity-35"
          style={{ borderColor: 'var(--border-default)', color: 'var(--text-secondary)' }}
          aria-label="Decrease"
        >
          <Minus className="h-3.5 w-3.5" />
        </button>

        <input
          type="text"
          inputMode="numeric"
          value={String(value)}
          disabled={disabled}
          onFocus={() => setFocused(true)}
          onBlur={() => setFocused(false)}
          onKeyDown={handleKeyDown}
          onChange={(e) => {
            const digits = e.target.value.replace(/[^0-9]/g, '');
            if (digits === '') {
              onChange(min);
              return;
            }
            onChange(clamp(parseInt(digits, 10)));
          }}
          className="min-w-0 flex-1 bg-transparent px-2.5 text-center font-mono text-sm font-medium outline-none"
          style={{ color: 'var(--text-primary)' }}
        />

        {unit && (
          <span
            className="pr-2 text-[11px] font-medium select-none"
            style={{ color: 'var(--text-muted)' }}
          >
            {unit}
          </span>
        )}

        <button
          type="button"
          disabled={disabled || value >= max}
          onClick={() => adjust(step)}
          className="flex h-full w-8 shrink-0 items-center justify-center border-l transition-colors hover:bg-blue-500/10 disabled:opacity-35"
          style={{ borderColor: 'var(--border-default)', color: 'var(--text-secondary)' }}
          aria-label="Increase"
        >
          <Plus className="h-3.5 w-3.5" />
        </button>
      </div>
    </div>
  );
}
