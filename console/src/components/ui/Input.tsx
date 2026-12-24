import { useId, useState, type KeyboardEventHandler, type ReactNode } from 'react';
import { Eye, EyeOff, X } from 'lucide-react';
import { useI18n } from '../../lib/i18n';

interface TextInputProps {
  label?: string;
  labelExtra?: ReactNode;
  hint?: string;
  value: string;
  onChange: (value: string) => void;
  type?: 'text' | 'password' | 'url' | 'email' | 'date' | 'datetime-local';
  inputLabel?: string;
  inputClassName?: string;
  maxLength?: number;
  autoComplete?: string;
  autoFocus?: boolean;
  onKeyDown?: KeyboardEventHandler<HTMLInputElement>;
  placeholder?: string;
  required?: boolean;
  disabled?: boolean;
  clearable?: boolean;
  leftIcon?: ReactNode;
  className?: string;
}

export function TextInput({
  label,
  labelExtra,
  hint,
  value,
  onChange,
  type = 'text',
  inputLabel,
  inputClassName = '',
  maxLength,
  autoComplete,
  autoFocus,
  onKeyDown,
  placeholder,
  required,
  disabled,
  clearable,
  leftIcon,
  className = '',
}: TextInputProps) {
  const id = useId();
  const { t } = useI18n();
  const [focused, setFocused] = useState(false);
  const [reveal, setReveal] = useState(false);

  const effectiveType = type === 'password' && reveal ? 'text' : type;
  const passwordToggleLabel = t(reveal ? 'input.hidePassword' : 'input.showPassword');

  return (
    <div className={className}>
      {(label || labelExtra) && (
        <div className="mb-1 flex flex-wrap items-center justify-between gap-1.5">
          {label ? (
            <label
              htmlFor={id}
              className="block text-xs font-medium"
              style={{ color: 'var(--text-secondary)' }}
            >
              {label}
              {required && (
                <span className="ml-0.5" style={{ color: 'var(--status-danger-text)' }}>
                  *
                </span>
              )}
            </label>
          ) : (
            <span />
          )}
          {labelExtra}
        </div>
      )}
      <div
        className={`flex h-8 items-center gap-2 rounded-md border bg-[var(--bg-surface)] px-2.5 transition-[border-color,box-shadow] duration-120 ${
          focused
            ? 'border-[var(--accent)] shadow-[0_0_0_2px_var(--accent-soft)]'
            : disabled
              ? 'border-[var(--border-strong)] opacity-55'
              : 'border-[var(--border-strong)] hover:border-[var(--border-hover)]'
        }`}
      >
        {leftIcon && (
          <span className="shrink-0" style={{ color: 'var(--text-muted)' }}>
            {leftIcon}
          </span>
        )}
        <input
          id={id}
          type={effectiveType}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onFocus={() => setFocused(true)}
          onBlur={() => setFocused(false)}
          placeholder={placeholder}
          required={required}
          disabled={disabled}
          aria-label={inputLabel}
          maxLength={maxLength}
          autoComplete={autoComplete}
          autoFocus={autoFocus}
          onKeyDown={onKeyDown}
          className={`min-w-0 flex-1 bg-transparent text-[13px] outline-none placeholder:text-[var(--text-muted)] ${inputClassName}`}
          style={{ color: 'var(--text-primary)' }}
        />
        {clearable && value && !disabled && (
          <button
            type="button"
            onClick={() => onChange('')}
            className="cursor-pointer rounded p-0.5 transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            style={{ color: 'var(--text-muted)' }}
            aria-label={t('input.clear')}
            title={t('input.clear')}
          >
            <X className="h-3 w-3" />
          </button>
        )}
        {type === 'password' && (
          <button
            type="button"
            onClick={() => setReveal((v) => !v)}
            className="cursor-pointer rounded p-0.5 transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            style={{ color: 'var(--text-muted)' }}
            aria-label={passwordToggleLabel}
            title={passwordToggleLabel}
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
