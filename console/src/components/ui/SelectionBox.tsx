import { Check, Minus } from 'lucide-react';

export function SelectionBox({ checked, mixed = false, disabled = false, label, onChange }: {
  checked: boolean; mixed?: boolean; disabled?: boolean; label: string; onChange: () => void;
}) {
  const active = checked || mixed;
  return <button type="button" role="checkbox" aria-checked={mixed ? 'mixed' : checked} aria-label={label}
    title={label} disabled={disabled} onClick={onChange}
    className={`grid size-4 cursor-pointer place-items-center rounded border transition-[background-color,border-color,transform] duration-100 active:scale-95 focus-visible:outline-2 focus-visible:outline-[var(--accent)] disabled:cursor-not-allowed disabled:opacity-40 disabled:active:scale-100 ${
      active
        ? 'border-[var(--accent-btn)] bg-[var(--accent-btn)] text-white'
        : 'border-[var(--border-strong)] bg-[var(--bg-surface)] hover:border-[var(--accent)]'
    }`}>
    {checked ? <Check size={12} strokeWidth={2.5} /> : mixed ? <Minus size={12} strokeWidth={2.5} /> : null}
  </button>;
}
