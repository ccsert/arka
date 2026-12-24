import { useEffect, useRef, useState, type ReactNode } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { AlertTriangle, ShieldAlert, X } from 'lucide-react';
import { useI18n } from '../../lib/i18n';
import { Button } from './Button';
import { TextInput } from './Input';
import { AppSwitch } from './Switch';

export interface ConfirmDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: string;
  impact?: string;
  targetName?: string;
  confirmText?: string;
  confirmCheckboxLabel?: string;
  confirmLabel?: string;
  cancelLabel?: string;
  variant?: 'danger' | 'warning' | 'primary';
  loading?: boolean;
  confirmDisabled?: boolean;
  returnFocusTo?: () => HTMLElement | null;
  onConfirm: () => void;
  children?: ReactNode;
}

export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  description,
  impact,
  targetName,
  confirmText,
  confirmCheckboxLabel,
  confirmLabel,
  cancelLabel,
  variant = 'danger',
  loading = false,
  confirmDisabled = false,
  returnFocusTo,
  onConfirm,
  children,
}: ConfirmDialogProps) {
  const { t } = useI18n();
  const contentRef = useRef<HTMLDivElement>(null);
  const [typed, setTyped] = useState('');
  const [acknowledged, setAcknowledged] = useState(false);

  useEffect(() => {
    if (!open) {
      setTyped('');
      setAcknowledged(false);
    }
  }, [open]);

  const textMatches = !confirmText || typed.trim() === confirmText;
  const checkMatches = !confirmCheckboxLabel || acknowledged;
  const canConfirm = textMatches && checkMatches && !loading && !confirmDisabled;

  const isDanger = variant === 'danger';
  const isWarning = variant === 'warning';
  const iconColor = isDanger
    ? 'var(--status-danger-text)'
    : isWarning
      ? 'var(--status-warning-text)'
      : 'var(--accent-text)';
  const iconBg = isDanger
    ? 'var(--status-danger-bg)'
    : isWarning
      ? 'var(--status-warning-bg)'
      : 'var(--accent-soft)';

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="lin-scrim fixed inset-0 z-50" />
        <Dialog.Content
          ref={contentRef}
          data-arka-modal
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            const textField = contentRef.current?.querySelector<HTMLInputElement>('input:not([disabled])');
            if (textField) textField.focus({ preventScroll: true });
            else contentRef.current?.focus({ preventScroll: true });
          }}
          onCloseAutoFocus={(event) => {
            const el = returnFocusTo?.();
            if (el && !el.matches(':disabled')) { event.preventDefault(); el.focus(); }
          }}
          className="lin-dialog lin-dialog-animate fixed inset-0 z-50 m-auto h-fit max-h-[88dvh] w-[calc(100vw-2rem)] max-w-md overflow-y-auto rounded-xl p-5"
        >
          <div className="mb-3 flex items-start justify-between gap-3">
            <div className="flex items-start gap-2.5">
              <span
                className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-md"
                style={{ backgroundColor: iconBg, color: iconColor }}
              >
                {isDanger ? <ShieldAlert className="h-4 w-4" /> : <AlertTriangle className="h-4 w-4" />}
              </span>
              <div className="min-w-0">
                <Dialog.Title className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {title}
                </Dialog.Title>
                <Dialog.Description className="mt-1 text-xs leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
                  {description}
                </Dialog.Description>
              </div>
            </div>
            <Dialog.Close
              aria-label={t('common.close')}
              title={t('common.close')}
              className="shrink-0 cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
              style={{ color: 'var(--text-muted)' }}
            >
              <X className="h-4 w-4" />
            </Dialog.Close>
          </div>

          {targetName && (
            <div
              className="mb-3 rounded-md border px-3 py-2 font-mono text-xs break-all"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-primary)',
              }}
            >
              {targetName}
            </div>
          )}

          {impact && (
            <div
              className="mb-3 rounded-md border px-3 py-2 text-xs leading-relaxed"
              style={{
                backgroundColor: isDanger ? 'var(--status-danger-bg)' : 'var(--status-warning-bg)',
                borderColor: isDanger ? 'var(--status-danger-border)' : 'var(--status-warning-border)',
                color: isDanger ? 'var(--status-danger-text)' : 'var(--status-warning-text)',
              }}
            >
              {impact}
            </div>
          )}

          {children && <div className="mb-3">{children}</div>}

          {confirmText && (
            <div className="mb-3 space-y-1.5">
              <TextInput
                label={t('confirm.typeToConfirm', { target: confirmText })}
                value={typed}
                onChange={setTyped}
                placeholder={confirmText}
              />
            </div>
          )}

          {confirmCheckboxLabel && (
            <div
              className="mb-3 rounded-md border px-3 py-2.5"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              <AppSwitch
                checked={acknowledged}
                onCheckedChange={setAcknowledged}
                label={confirmCheckboxLabel}
              />
            </div>
          )}

          <div
            className="flex justify-end gap-2 border-t pt-3.5"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <Dialog.Close asChild>
              <Button type="button" variant="secondary" disabled={loading}>
                {cancelLabel ?? t('common.cancel')}
              </Button>
            </Dialog.Close>
            <Button
              type="button"
              variant={isDanger ? 'danger' : 'primary'}
              disabled={!canConfirm}
              onClick={onConfirm}
            >
              {loading ? t('confirm.processing') : (confirmLabel ?? t('common.confirm'))}
            </Button>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
