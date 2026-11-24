import { useState, type ReactNode } from 'react';
import { Eye, EyeOff, X } from 'lucide-react';

interface TextInputProps {
  label?: string;
  hint?: string;
  value: string;
  onChange: (value: string) => void;
  type?: 'text' | 'password' | 'url';
  placeholder?: string;
  required?: boolean;
  disabled?: boolean;
  clearable?: boolean;
  leftIcon?: ReactNode;
  className?: string;
}

export function TextInput({
  label,
  hint,
  value,
  onChange,
  type = 'text',
  placeholder,
  required,
  disabled,
  clearable,
  leftIcon,
  className = '',
}: TextInputProps) {
  const [focused, setFocused] = useState(false);
  const [reveal, setReveal] = useState(false);

  const effectiveType = type === 'password' && reveal ? 'text' : type;

  return (
    <div className={className}>
      {label && (
        <label className="mb-1.5 block text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
          {label}
          {required && <span className="ml-0.5 text-rose-500">*</span>}
        </label>
      )}
      <div
        className="flex h-9 items-center gap-2 rounded-lg border px-3 transition-all"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: focused ? 'var(--accent)' : 'var(--border-strong)',
          boxShadow: focused ? '0 0 0 3px var(--accent-soft)' : 'var(--shadow-sm)',
          opacity: disabled ? 0.6 : 1,
        }}
      >
        {leftIcon && (
          <span className="shrink-0" style={{ color: 'var(--text-muted)' }}>
            {leftIcon}
          </span>
        )}
        <input
          type={effectiveType}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onFocus={() => setFocused(true)}
          onBlur={() => setFocused(false)}
          placeholder={placeholder}
          required={required}
          disabled={disabled}
          className="min-w-0 flex-1 bg-transparent text-sm outline-none placeholder:opacity-50"
          style={{ color: 'var(--text-primary)' }}
        />
        {clearable && value && !disabled && (
          <button
            type="button"
            onClick={() => onChange('')}
            className="rounded p-0.5 transition-colors hover:opacity-80"
            style={{ color: 'var(--text-muted)' }}
            aria-label="Clear"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        )}
        {type === 'password' && (
          <button
            type="button"
            onClick={() => setReveal((v) => !v)}
            className="rounded p-0.5 transition-colors hover:opacity-80"
            style={{ color: 'var(--text-muted)' }}
            aria-label={reveal ? 'Hide password' : 'Show password'}
          >
            {reveal ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
          </button>
        )}
      </div>
      {hint && (
        <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
          {hint}
        </p>
      )}
    </div>
  );
}
