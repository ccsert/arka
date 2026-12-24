import { useId, useState, type KeyboardEvent } from 'react';
import { Minus, Plus } from 'lucide-react';
import { useI18n } from '../../lib/i18n';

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
  const id = useId();
  const { t } = useI18n();
  const [focused, setFocused] = useState(false);

  // Keep saved values inside the announced range even when they exceed a UI default.
  const effectiveMin = Math.min(min, value);
  const effectiveMax = Math.max(max, value);
  const clamp = (n: number) => Math.max(effectiveMin, Math.min(effectiveMax, n));
  const adjust = (delta: number) => {
    if (!disabled) onChange(clamp(value + delta));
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
        <label
          htmlFor={id}
          className="mb-1 block text-xs font-medium"
          style={{ color: 'var(--text-secondary)' }}
        >
          {label}
        </label>
      )}
      <div
        className={`flex h-8 items-center overflow-hidden rounded-md border bg-[var(--bg-surface)] transition-[border-color,box-shadow] duration-120 ${
          focused
            ? 'border-[var(--accent)] shadow-[0_0_0_2px_var(--accent-soft)]'
            : disabled
              ? 'border-[var(--border-strong)] opacity-55'
              : 'border-[var(--border-strong)] hover:border-[var(--border-hover)]'
        }`}
      >
        <button
          type="button"
          disabled={disabled || value <= effectiveMin}
          onClick={() => adjust(-step)}
          className="flex h-full w-7 shrink-0 cursor-pointer items-center justify-center border-r transition-colors hover:bg-[var(--bg-hover)] active:bg-[var(--bg-active)] disabled:cursor-not-allowed disabled:opacity-35"
          style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
          aria-label={t('input.decrease')}
          title={t('input.decrease')}
        >
          <Minus className="h-3 w-3" />
        </button>

        <input
          id={id}
          type="text"
          inputMode="numeric"
          role="spinbutton"
          aria-label={label ? undefined : t('input.number')}
          aria-valuenow={value}
          aria-valuemin={effectiveMin}
          aria-valuemax={effectiveMax}
          value={String(value)}
          disabled={disabled}
          onFocus={() => setFocused(true)}
          onBlur={() => setFocused(false)}
          onKeyDown={handleKeyDown}
          onChange={(e) => {
            const digits = e.target.value.replace(/[^0-9]/g, '');
            onChange(digits === '' ? min : clamp(parseInt(digits, 10)));
          }}
          className="tabular-nums min-w-0 flex-1 bg-transparent px-2 text-center font-mono text-[13px] font-medium outline-none"
          style={{ color: 'var(--text-primary)' }}
        />

        {unit && (
          <span className="pr-2 text-[11px] select-none" style={{ color: 'var(--text-muted)' }}>
            {unit}
          </span>
        )}

        <button
          type="button"
          disabled={disabled || value >= effectiveMax}
          onClick={() => adjust(step)}
          className="flex h-full w-7 shrink-0 cursor-pointer items-center justify-center border-l transition-colors hover:bg-[var(--bg-hover)] active:bg-[var(--bg-active)] disabled:cursor-not-allowed disabled:opacity-35"
          style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
          aria-label={t('input.increase')}
          title={t('input.increase')}
        >
          <Plus className="h-3 w-3" />
        </button>
      </div>
    </div>
  );
}
