import * as SelectPrimitive from '@radix-ui/react-select';
import { Check, ChevronDown } from 'lucide-react';
import type { ReactNode } from 'react';

export interface SelectOption {
  value: string;
  label: string;
  description?: string;
  icon?: ReactNode;
}

interface AppSelectProps {
  label?: string;
  value: string;
  onValueChange: (value: string) => void;
  options: SelectOption[];
  placeholder?: string;
  disabled?: boolean;
  className?: string;
}

export function AppSelect({
  label,
  value,
  onValueChange,
  options,
  placeholder = 'Select...',
  disabled,
  className = '',
}: AppSelectProps) {
  const selected = options.find((o) => o.value === value);

  return (
    <div className={className}>
      {label && (
        <label className="mb-1.5 block text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
          {label}
        </label>
      )}
      <SelectPrimitive.Root value={value} onValueChange={onValueChange} disabled={disabled}>
        <SelectPrimitive.Trigger
          className="flex h-9 w-full items-center justify-between gap-2 rounded-lg border px-3 text-sm outline-none transition-all focus:ring-2"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-strong)',
            color: 'var(--text-primary)',
            boxShadow: 'var(--shadow-sm)',
          }}
        >
          <span className="flex min-w-0 items-center gap-2 truncate">
            {selected?.icon}
            <SelectPrimitive.Value placeholder={placeholder} />
          </span>
          <SelectPrimitive.Icon>
            <ChevronDown className="h-4 w-4 shrink-0" style={{ color: 'var(--text-muted)' }} />
          </SelectPrimitive.Icon>
        </SelectPrimitive.Trigger>

        <SelectPrimitive.Portal>
          <SelectPrimitive.Content
            position="popper"
            sideOffset={6}
            className="arka-elevated z-50 max-h-72 min-w-[var(--radix-select-trigger-width)] overflow-hidden rounded-xl p-1"
          >
            <SelectPrimitive.Viewport className="space-y-0.5">
              {options.map((opt) => (
                <SelectPrimitive.Item
                  key={opt.value}
                  value={opt.value}
                  className="relative flex cursor-pointer select-none items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-sm outline-none transition-colors data-[highlighted]:bg-blue-500/12"
                  style={{ color: 'var(--text-primary)' }}
                >
                  <div className="flex min-w-0 items-center gap-2">
                    {opt.icon}
                    <div className="min-w-0">
                      <SelectPrimitive.ItemText>{opt.label}</SelectPrimitive.ItemText>
                      {opt.description && (
                        <div className="truncate text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {opt.description}
                        </div>
                      )}
                    </div>
                  </div>
                  <SelectPrimitive.ItemIndicator>
                    <Check className="h-4 w-4 shrink-0" style={{ color: 'var(--accent)' }} />
                  </SelectPrimitive.ItemIndicator>
                </SelectPrimitive.Item>
              ))}
            </SelectPrimitive.Viewport>
          </SelectPrimitive.Content>
        </SelectPrimitive.Portal>
      </SelectPrimitive.Root>
    </div>
  );
}
