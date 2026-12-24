import { useEffect, useRef, useState } from 'react';
import { Check, Copy } from 'lucide-react';
import { copyToClipboard } from '../../lib/clipboard';
import { useI18n } from '../../lib/i18n';
import { useToast } from './Toast';

export function CopyButton({
  value,
  label,
  title,
  silent = false,
  className = '',
}: {
  value: string;
  label?: string;
  title?: string;
  silent?: boolean;
  className?: string;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    };
  }, []);

  const handleCopy = async (e: React.MouseEvent) => {
    e.stopPropagation();
    if (!value) return;
    const ok = await copyToClipboard(value);
    if (ok) {
      setCopied(true);
      if (!silent) {
        toast.success(t('common.copied'), { durationMs: 2000 });
      }
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopied(false), 1400);
    } else {
      toast.error(t('toast.copyFailed'));
    }
  };

  const accessibleLabel = copied ? t('common.copied') : title ?? label ?? t('common.copy');

  return (
    <button
      type="button"
      onClick={(e) => void handleCopy(e)}
      title={accessibleLabel}
      aria-label={accessibleLabel}
      className={`inline-flex shrink-0 cursor-pointer items-center gap-1 rounded p-1 transition-[background-color,color,transform] duration-100 hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] active:scale-95 ${className}`}
      style={{ color: copied ? 'var(--status-success-text)' : 'var(--text-muted)' }}
    >
      {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
      {label && <span className="text-xs">{copied ? t('common.copied') : label}</span>}
    </button>
  );
}
