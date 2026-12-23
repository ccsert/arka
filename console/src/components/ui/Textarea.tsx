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
        className={`w-full rounded-md border px-2.5 py-2 text-xs outline-none transition-colors placeholder:text-[var(--text-muted)] ${
          mono ? 'font-mono' : ''
        }`}
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: focused ? 'var(--accent)' : 'var(--border-strong)',
          boxShadow: focused ? '0 0 0 2px var(--accent-soft)' : 'none',
          color: 'var(--text-primary)',
          opacity: disabled ? 0.55 : 1,
        }}
      />
      {hint && (
        <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
          {hint}
        </p>
      )}
    </div>
  );
}
