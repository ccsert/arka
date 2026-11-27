import { useState } from 'react';
import { Check, Copy } from 'lucide-react';
import { useI18n } from '../../lib/i18n';

export function CopyButton({
  value,
  label,
  title,
  className = '',
}: {
  value: string;
  label?: string;
  title?: string;
  className?: string;
}) {
  const { t } = useI18n();
  const [copied, setCopied] = useState(false);

  const handleCopy = async (e: React.MouseEvent) => {
    e.stopPropagation();
    if (!value) return;
    await navigator.clipboard.writeText(value);
    setCopied(true);
    setTimeout(() => setCopied(false), 1400);
  };

  return (
    <button
      type="button"
      onClick={(e) => void handleCopy(e)}
      title={copied ? t('common.copied') : title ?? label ?? t('common.copy')}
      className={`inline-flex shrink-0 cursor-pointer items-center gap-1 rounded p-1 transition-colors hover:bg-[var(--bg-hover)] ${className}`}
      style={{ color: copied ? '#10b981' : 'var(--text-muted)' }}
    >
      {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
      {label && <span className="text-[11px]">{copied ? t('common.copied') : label}</span>}
    </button>
  );
}
