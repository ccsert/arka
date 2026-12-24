import { useId, useState } from 'react';

interface TextareaProps {
  label?: string;
  hint?: string;
  value: string;
  onChange: (value: string) => void;
  rows?: number;
  placeholder?: string;
  required?: boolean;
  disabled?: boolean;
  mono?: boolean;
  className?: string;
}

export function Textarea({
  label,
  hint,
  value,
  onChange,
  rows = 4,
  placeholder,
  required,
  disabled,
  mono = false,
  className = '',
}: TextareaProps) {
  const id = useId();
  const [focused, setFocused] = useState(false);

  return (
    <div className={className}>
      {label && (
        <label
          htmlFor={id}
          className="mb-1 block text-xs font-medium"
          style={{ color: 'var(--text-secondary)' }}
        >
          {label}
          {required && (
            <span className="ml-0.5" style={{ color: 'var(--status-danger-text)' }}>
              *
            </span>
          )}
        </label>
      )}
      <textarea
        id={id}
        rows={rows}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        onFocus={() => setFocused(true)}
        onBlur={() => setFocused(false)}
        placeholder={placeholder}
        required={required}
        disabled={disabled}
        className={`w-full rounded-md border bg-[var(--bg-surface)] px-2.5 py-2 text-xs text-[var(--text-primary)] outline-none transition-[border-color,box-shadow] duration-120 placeholder:text-[var(--text-muted)] ${
          focused
            ? 'border-[var(--accent)] shadow-[0_0_0_2px_var(--accent-soft)]'
            : disabled
              ? 'border-[var(--border-strong)] opacity-55'
              : 'border-[var(--border-strong)] hover:border-[var(--border-hover)]'
        } ${mono ? 'font-mono' : ''}`}
      />
      {hint && (
        <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
          {hint}
        </p>
      )}
    </div>
  );
}
