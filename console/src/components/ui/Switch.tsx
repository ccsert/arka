import * as SwitchPrimitive from '@radix-ui/react-switch';

interface AppSwitchProps {
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  label?: string;
  description?: string;
  disabled?: boolean;
  ariaLabel?: string;
}

export function AppSwitch({
  checked,
  onCheckedChange,
  label,
  description,
  disabled,
  ariaLabel,
}: AppSwitchProps) {
  return (
    <label className={`flex items-start gap-2.5 ${disabled ? 'opacity-55' : 'cursor-pointer'}`}>
      <SwitchPrimitive.Root
        checked={checked}
        onCheckedChange={onCheckedChange}
        disabled={disabled}
        aria-label={ariaLabel}
        className={`relative mt-0.5 inline-flex h-[18px] w-8 shrink-0 items-center rounded-full border transition-colors duration-150 outline-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--accent)] ${
          checked
            ? 'border-[var(--accent-btn)] bg-[var(--accent-btn)]'
            : 'border-[var(--border-strong)] bg-[var(--bg-subtle)] hover:border-[var(--border-hover)]'
        }`}
      >
        <SwitchPrimitive.Thumb
          className={`block h-3 w-3 rounded-full bg-white shadow-xs transition-transform duration-150 ease-out ${
            checked ? 'translate-x-4' : 'translate-x-0.5'
          }`}
        />
      </SwitchPrimitive.Root>
      {(label || description) && (
        <div className="min-w-0">
          {label && (
            <div className="text-[13px] font-medium" style={{ color: 'var(--text-primary)' }}>
              {label}
            </div>
          )}
          {description && (
            <div className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
              {description}
            </div>
          )}
        </div>
      )}
    </label>
  );
}
