import * as SwitchPrimitive from '@radix-ui/react-switch';

interface AppSwitchProps {
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  label?: string;
  description?: string;
  disabled?: boolean;
}

export function AppSwitch({
  checked,
  onCheckedChange,
  label,
  description,
  disabled,
}: AppSwitchProps) {
  return (
    <label className={`flex items-start gap-3 ${disabled ? 'opacity-60' : 'cursor-pointer'}`}>
      <SwitchPrimitive.Root
        checked={checked}
        onCheckedChange={onCheckedChange}
        disabled={disabled}
        className="relative mt-0.5 inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors outline-none focus-visible:ring-2"
        style={{
          backgroundColor: checked ? 'var(--accent)' : 'var(--bg-subtle)',
          borderColor: checked ? 'var(--accent)' : 'var(--border-strong)',
        }}
      >
        <SwitchPrimitive.Thumb
          className={`block h-3.5 w-3.5 rounded-full bg-white shadow transition-transform ${
            checked ? 'translate-x-4.5' : 'translate-x-0.5'
          }`}
        />
      </SwitchPrimitive.Root>
      {(label || description) && (
        <div className="min-w-0">
          {label && (
            <div className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
              {label}
            </div>
          )}
          {description && (
            <div className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
              {description}
            </div>
          )}
        </div>
      )}
    </label>
  );
}
