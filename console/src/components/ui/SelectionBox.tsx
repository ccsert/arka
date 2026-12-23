import { Check, Minus } from 'lucide-react';

export function SelectionBox({ checked, mixed = false, disabled = false, label, onChange }: {
  checked: boolean; mixed?: boolean; disabled?: boolean; label: string; onChange: () => void;
}) {
  return <button type="button" role="checkbox" aria-checked={mixed ? 'mixed' : checked} aria-label={label}
    title={label} disabled={disabled} onClick={onChange}
    className="grid size-4 place-items-center rounded border border-[var(--border-strong)] focus-visible:outline-2 focus-visible:outline-[var(--accent)] disabled:opacity-40"
    style={{ backgroundColor: checked || mixed ? 'var(--accent)' : undefined, color: checked || mixed ? 'white' : undefined }}>
    {checked ? <Check size={12} /> : mixed ? <Minus size={12} /> : null}
  </button>;
}
