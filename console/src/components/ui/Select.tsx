import {
  useEffect,
  useId,
  useMemo,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import * as SelectPrimitive from '@radix-ui/react-select';
import { Check, ChevronDown, Search, X } from 'lucide-react';
import { useI18n } from '../../lib/i18n';
import { selectPlacement } from './selectPlacement';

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
  placeholder,
  searchPlaceholder,
  searchable,
  disabled,
  className = '',
}: AppSelectProps) {
  const id = useId();
  const { t } = useI18n();
  const resolvedPlaceholder = placeholder ?? t('select.placeholder');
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
        placeholder={resolvedPlaceholder}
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
          className="group flex h-8 w-full cursor-pointer items-center justify-between gap-2 rounded-md border border-[var(--border-strong)] bg-[var(--bg-surface)] px-2.5 text-[13px] text-[var(--text-primary)] outline-none transition-[border-color,box-shadow,background-color] duration-120 hover:border-[var(--border-hover)] focus-visible:border-[var(--accent)] focus-visible:shadow-[0_0_0_2px_var(--accent-soft)] data-[state=open]:border-[var(--accent)] data-[state=open]:shadow-[0_0_0_2px_var(--accent-soft)] disabled:cursor-not-allowed disabled:opacity-55"
        >
          <span className="flex min-w-0 items-center gap-2 truncate">
            {selected?.icon}
            <SelectPrimitive.Value placeholder={resolvedPlaceholder} />
          </span>
          <SelectPrimitive.Icon>
            <ChevronDown
              className="h-3.5 w-3.5 shrink-0 transition-transform duration-150 group-data-[state=open]:rotate-180"
              style={{ color: 'var(--text-muted)' }}
            />
          </SelectPrimitive.Icon>
        </SelectPrimitive.Trigger>

        <SelectPrimitive.Portal>
          <SelectPrimitive.Content
            position="popper"
            sideOffset={4}
            align="start"
            collisionPadding={8}
            className="lin-popover lin-popover-animate z-[60] max-h-[min(16rem,var(--radix-select-content-available-height))] min-w-[var(--radix-select-trigger-width)] max-w-[calc(100vw-1rem)] overflow-hidden rounded-lg p-1"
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
  const [coords, setCoords] = useState<ReturnType<typeof selectPlacement>>();
  const listId = id + '-list';
  const searchRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const positioned = open && Boolean(coords);
  useLayoutEffect(() => {
    if (positioned) searchInputRef.current?.focus({ preventScroll: true });
  }, [positioned]);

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

  useLayoutEffect(() => {
    if (!open) return;
    const updatePosition = () => {
      const rect = triggerRef.current?.getBoundingClientRect();
      const list = listRef.current;
      if (!rect || !list) return;
      const viewport = window.visualViewport;
      const next = selectPlacement(rect, {
        left: viewport?.offsetLeft ?? 0, top: viewport?.offsetTop ?? 0,
        width: viewport?.width ?? window.innerWidth, height: viewport?.height ?? window.innerHeight,
      }, list.scrollHeight + (searchRef.current?.offsetHeight ?? 0) + 2);
      setCoords((old) => old && old.anchor === next.anchor && old.left === next.left && old.width === next.width &&
        old.maxHeight === next.maxHeight && old.above === next.above ? old : next);
    };
    updatePosition();
    window.addEventListener('resize', updatePosition);
    window.addEventListener('scroll', updatePosition, true);
    window.visualViewport?.addEventListener('resize', updatePosition);
    window.visualViewport?.addEventListener('scroll', updatePosition);
    const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(updatePosition);
    if (triggerRef.current) observer?.observe(triggerRef.current);
    return () => {
      observer?.disconnect();
      window.removeEventListener('resize', updatePosition);
      window.removeEventListener('scroll', updatePosition, true);
      window.visualViewport?.removeEventListener('resize', updatePosition);
      window.visualViewport?.removeEventListener('scroll', updatePosition);
    };
  }, [open, filtered]);

  useEffect(() => {
    if (!open) {
      setQuery('');
      setCoords(undefined);
    }
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (e: PointerEvent) => {
      const target = e.target as Node | null;
      if (!target) return;
      if (triggerRef.current?.contains(target) || popoverRef.current?.contains(target)) {
        return;
      }
      setOpen(false);
    };
    document.addEventListener('pointerdown', onPointerDown);
    return () => document.removeEventListener('pointerdown', onPointerDown);
  }, [open]);

  useEffect(() => {
    setActiveIdx(0);
  }, [query, open]);

  useEffect(() => {
    if (!open) return;
    const el = listRef.current?.querySelector<HTMLElement>(`[data-opt-idx="${activeIdx}"]`);
    const list = listRef.current;
    if (el && list) {
      const row = el.getBoundingClientRect();
      const box = list.getBoundingClientRect();
      if (row.top < box.top) list.scrollTop -= box.top - row.top;
      if (row.bottom > box.bottom) list.scrollTop += row.bottom - box.bottom;
    }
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
        aria-controls={open ? listId : undefined}
        onKeyDown={(event) => {
          if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault();
            setOpen(true);
          }
        }}
        disabled={disabled}
        onClick={() => setOpen((v) => !v)}
        className={`flex h-8 w-full cursor-pointer items-center justify-between gap-2 rounded-md border bg-[var(--bg-surface)] px-2.5 text-left text-[13px] outline-none transition-[border-color,box-shadow,background-color] duration-120 focus-visible:border-[var(--accent)] focus-visible:shadow-[0_0_0_2px_var(--accent-soft)] disabled:cursor-not-allowed disabled:opacity-55 ${
          open ? 'border-[var(--accent)] shadow-[0_0_0_2px_var(--accent-soft)]' : 'border-[var(--border-strong)] hover:border-[var(--border-hover)]'
        }`}
        style={{
          color: selected ? 'var(--text-primary)' : 'var(--text-muted)',
        }}
      >
        <span className="flex min-w-0 items-center gap-2 truncate">
          {selected?.icon}
          <span className="truncate">{selected?.label ?? placeholder}</span>
        </span>
        <ChevronDown
          className={`h-3.5 w-3.5 shrink-0 transition-transform duration-150 ${open ? 'rotate-180' : ''}`}
          style={{ color: 'var(--text-muted)' }}
        />
      </button>

      {open &&
        createPortal(
          <div
            ref={popoverRef}
            className="lin-popover lin-popover-animate pointer-events-auto fixed z-[65] flex flex-col overflow-hidden rounded-lg"
            data-side={coords?.above ? 'top' : 'bottom'}
            style={{
              top: coords?.anchor, left: coords?.left, width: coords?.width,
              maxHeight: coords?.maxHeight, transform: coords?.above ? 'translateY(-100%)' : undefined,
              visibility: coords ? undefined : 'hidden',
            }}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.preventDefault();
                setOpen(false);
                triggerRef.current?.focus();
              } else if (e.key === 'Tab') {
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
              ref={searchRef}
              className="flex shrink-0 items-center gap-1.5 border-b px-2.5 py-1.5"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <Search className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
              <input
                ref={searchInputRef}
                type="text"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                aria-label={searchPlaceholder ?? t('select.searchPlaceholder')}
                aria-controls={listId}
                aria-activedescendant={filtered[activeIdx] ? listId + '-option-' + activeIdx : undefined}
                placeholder={searchPlaceholder ?? t('select.searchPlaceholder')}
                className="min-w-0 flex-1 bg-transparent text-xs outline-none placeholder:text-[var(--text-muted)]"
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
              id={listId}
              role="listbox"
              aria-label={ariaLabel ?? label ?? placeholder}
              className="min-h-0 space-y-0.5 overflow-y-auto p-1"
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
                      id={listId + '-option-' + idx}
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
          triggerRef.current?.closest('[data-arka-modal]') ?? document.body,
        )}
    </div>
  );
}
