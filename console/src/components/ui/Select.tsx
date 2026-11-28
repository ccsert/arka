import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import * as SelectPrimitive from '@radix-ui/react-select';
import { Check, ChevronDown, Search, X } from 'lucide-react';
import { useI18n } from '../../lib/i18n';

export interface SelectOption {
  value: string;
  label: string;
  description?: string;
  icon?: ReactNode;
}

interface AppSelectProps {
  label?: string;
  ariaLabel?: string;
  value: string;
  onValueChange: (value: string) => void;
  options: SelectOption[];
  placeholder?: string;
  searchPlaceholder?: string;
  searchable?: boolean;
  disabled?: boolean;
  className?: string;
}

export function AppSelect({
  label,
  ariaLabel,
  value,
  onValueChange,
  options,
  placeholder = 'Select...',
  searchPlaceholder,
  searchable,
  disabled,
  className = '',
}: AppSelectProps) {
  const id = useId();
  const useSearchable = searchable ?? options.length >= 8;

  if (useSearchable) {
    return (
      <SearchableSelect
        id={id}
        label={label}
        ariaLabel={ariaLabel}
        value={value}
        onValueChange={onValueChange}
        options={options}
        placeholder={placeholder}
        searchPlaceholder={searchPlaceholder}
        disabled={disabled}
        className={className}
      />
    );
  }

  const selected = options.find((o) => o.value === value);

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
      <SelectPrimitive.Root value={value} onValueChange={onValueChange} disabled={disabled}>
        <SelectPrimitive.Trigger
          id={id}
          aria-label={ariaLabel}
          className="flex h-8 w-full cursor-pointer items-center justify-between gap-2 rounded-md border px-2.5 text-[13px] outline-none transition-colors focus:border-[var(--accent)] disabled:cursor-not-allowed disabled:opacity-55"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-strong)',
            color: 'var(--text-primary)',
          }}
        >
          <span className="flex min-w-0 items-center gap-2 truncate">
            {selected?.icon}
            <SelectPrimitive.Value placeholder={placeholder} />
          </span>
          <SelectPrimitive.Icon>
            <ChevronDown className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
          </SelectPrimitive.Icon>
        </SelectPrimitive.Trigger>

        <SelectPrimitive.Portal>
          <SelectPrimitive.Content
            position="popper"
            sideOffset={4}
            className="lin-popover z-[60] max-h-64 min-w-[var(--radix-select-trigger-width)] overflow-hidden rounded-lg p-1"
          >
            <SelectPrimitive.Viewport className="space-y-0.5">
              {options.map((opt) => (
                <SelectPrimitive.Item
                  key={opt.value}
                  value={opt.value}
                  className="relative flex cursor-pointer select-none items-center justify-between gap-2 rounded-md px-2 py-1.5 text-[13px] outline-none transition-colors data-[highlighted]:bg-[var(--bg-hover)]"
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
                    <Check className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--accent)' }} />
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

function SearchableSelect({
  id,
  label,
  ariaLabel,
  value,
  onValueChange,
  options,
  placeholder,
  searchPlaceholder,
  disabled,
  className,
}: {
  id: string;
  label?: string;
  ariaLabel?: string;
  value: string;
  onValueChange: (value: string) => void;
  options: SelectOption[];
  placeholder: string;
  searchPlaceholder?: string;
  disabled?: boolean;
  className: string;
}) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [activeIdx, setActiveIdx] = useState(0);
  const [coords, setCoords] = useState<{ top: number; left: number; width: number }>({
    top: 0,
    left: 0,
    width: 240,
  });

  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const popoverRef = useRef<HTMLDivElement | null>(null);
  const listRef = useRef<HTMLDivElement | null>(null);

  const selected = options.find((o) => o.value === value);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return options;
    return options.filter(
      (o) =>
        o.label.toLowerCase().includes(q) ||
        o.value.toLowerCase().includes(q) ||
        (o.description ?? '').toLowerCase().includes(q),
    );
  }, [options, query]);

  useEffect(() => {
    if (!open) {
      setQuery('');
      return;
    }
    const updatePosition = () => {
      const rect = triggerRef.current?.getBoundingClientRect();
      if (!rect) return;
      const estimatedHeight = 290;
      const spaceBelow = window.innerHeight - rect.bottom;
      const top =
        spaceBelow < estimatedHeight && rect.top > estimatedHeight
          ? Math.max(8, rect.top - estimatedHeight - 4)
          : rect.bottom + 4;
      setCoords({
        top,
        left: Math.min(rect.left, window.innerWidth - Math.max(rect.width, 220) - 8),
        width: Math.max(rect.width, 220),
      });
    };
    updatePosition();
    window.addEventListener('resize', updatePosition);
    window.addEventListener('scroll', updatePosition, true);
    return () => {
      window.removeEventListener('resize', updatePosition);
      window.removeEventListener('scroll', updatePosition, true);
    };
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (e: MouseEvent) => {
      const target = e.target as Node | null;
      if (!target) return;
      if (triggerRef.current?.contains(target) || popoverRef.current?.contains(target)) {
        return;
      }
      setOpen(false);
    };
    document.addEventListener('mousedown', onPointerDown);
    return () => document.removeEventListener('mousedown', onPointerDown);
  }, [open]);

  useEffect(() => {
    setActiveIdx(0);
  }, [query, open]);

  useEffect(() => {
    if (!open) return;
    const el = listRef.current?.querySelector<HTMLElement>(`[data-opt-idx="${activeIdx}"]`);
    el?.scrollIntoView({ block: 'nearest' });
  }, [activeIdx, open]);

  const choose = (val: string) => {
    onValueChange(val);
    setOpen(false);
    triggerRef.current?.focus();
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
      <button
        ref={triggerRef}
        id={id}
        type="button"
        role="combobox"
        aria-label={ariaLabel}
        aria-expanded={open}
        aria-haspopup="listbox"
        disabled={disabled}
        onClick={() => setOpen((v) => !v)}
        className="flex h-8 w-full cursor-pointer items-center justify-between gap-2 rounded-md border px-2.5 text-left text-[13px] outline-none transition-colors focus:border-[var(--accent)] disabled:cursor-not-allowed disabled:opacity-55"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: open ? 'var(--accent)' : 'var(--border-strong)',
          boxShadow: open ? '0 0 0 2px var(--accent-soft)' : 'none',
          color: selected ? 'var(--text-primary)' : 'var(--text-muted)',
        }}
      >
        <span className="flex min-w-0 items-center gap-2 truncate">
          {selected?.icon}
          <span className="truncate">{selected?.label ?? placeholder}</span>
        </span>
        <ChevronDown
          className={`h-3.5 w-3.5 shrink-0 transition-transform ${open ? 'rotate-180' : ''}`}
          style={{ color: 'var(--text-muted)' }}
        />
      </button>

      {open &&
        createPortal(
          <div
            ref={popoverRef}
            className="lin-popover pointer-events-auto fixed z-[65] overflow-hidden rounded-lg"
            style={{ top: coords.top, left: coords.left, width: coords.width }}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.preventDefault();
                setOpen(false);
                triggerRef.current?.focus();
              } else if (e.key === 'ArrowDown') {
                e.preventDefault();
                setActiveIdx((i) => Math.min(i + 1, Math.max(0, filtered.length - 1)));
              } else if (e.key === 'ArrowUp') {
                e.preventDefault();
                setActiveIdx((i) => Math.max(i - 1, 0));
              } else if (e.key === 'Enter' && filtered[activeIdx]) {
                e.preventDefault();
                choose(filtered[activeIdx].value);
              }
            }}
          >
            <div
              className="flex items-center gap-1.5 border-b px-2.5 py-1.5"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <Search className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
              <input
                autoFocus
                type="text"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={searchPlaceholder ?? t('select.searchPlaceholder')}
                className="min-w-0 flex-1 bg-transparent text-xs outline-none placeholder:opacity-55"
                style={{ color: 'var(--text-primary)' }}
              />
              {query && (
                <button
                  type="button"
                  onClick={() => setQuery('')}
                  aria-label={t('common.clearFilters')}
                  title={t('common.clearFilters')}
                  className="cursor-pointer rounded p-0.5 hover:bg-[var(--bg-hover)]"
                  style={{ color: 'var(--text-muted)' }}
                >
                  <X className="h-3 w-3" />
                </button>
              )}
            </div>

            <div
              ref={listRef}
              role="listbox"
              className="max-h-60 space-y-0.5 overflow-y-auto p-1"
            >
              {filtered.length === 0 ? (
                <div className="py-5 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('select.noMatches')}
                </div>
              ) : (
                filtered.map((opt, idx) => {
                  const isSelected = opt.value === value;
                  const isHighlighted = idx === activeIdx;
                  return (
                    <button
                      key={opt.value}
                      type="button"
                      role="option"
                      aria-selected={isSelected}
                      data-opt-idx={idx}
                      onMouseEnter={() => setActiveIdx(idx)}
                      onClick={() => choose(opt.value)}
                      className="flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[13px] transition-colors"
                      style={{
                        backgroundColor: isHighlighted ? 'var(--bg-hover)' : 'transparent',
                        color: 'var(--text-primary)',
                      }}
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        {opt.icon}
                        <div className="min-w-0">
                          <div className="truncate">{opt.label}</div>
                          {opt.description && (
                            <div className="truncate text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              {opt.description}
                            </div>
                          )}
                        </div>
                      </div>
                      {isSelected && (
                        <Check className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--accent)' }} />
                      )}
                    </button>
                  );
                })
              )}
            </div>
          </div>,
          document.body,
        )}
    </div>
  );
}
