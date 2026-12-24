import { useRef, type ReactNode } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { X } from 'lucide-react';
import { useI18n } from '../../lib/i18n';

export interface ModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: string;
  size?: 'sm' | 'md' | 'lg' | 'xl' | '2xl' | 'wide' | 'canvas';
  children: ReactNode;
}

export function Modal({
  open,
  onOpenChange,
  title,
  description,
  size = 'md',
  children,
}: ModalProps) {
  const { t } = useI18n();
  const contentRef = useRef<HTMLDivElement>(null);
  const maxWidthCls =
    size === 'sm'
      ? 'max-w-sm'
      : size === 'lg'
        ? 'max-w-xl'
        : size === 'xl'
          ? 'max-w-2xl'
          : size === '2xl'
            ? 'max-w-3xl'
            : size === 'wide' ? 'max-w-6xl' : size === 'canvas' ? 'max-w-none' : 'max-w-md';

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="lin-scrim fixed inset-0 z-40" />
        <Dialog.Content
          ref={contentRef}
          data-arka-modal
          onOpenAutoFocus={(event) => {
            const explicit = contentRef.current?.querySelector<HTMLElement>('[autofocus]');
            if (explicit) return;
            event.preventDefault();
            contentRef.current?.focus({ preventScroll: true });
          }}
          className={`lin-dialog lin-dialog-animate fixed inset-0 z-50 m-auto flex flex-col overflow-hidden w-[calc(100vw-2rem)] ${maxWidthCls} ${
            size === 'canvas' ? 'h-[calc(100dvh-2rem)]' : 'h-fit max-h-[88dvh]'
          } rounded-xl`}
        >
          <div
            className="flex shrink-0 items-start justify-between gap-3 border-b px-5 py-3.5"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <div className="min-w-0">
              <Dialog.Title className="text-sm font-semibold tracking-[-0.01em]" style={{ color: 'var(--text-primary)' }}>
                {title}
              </Dialog.Title>
              <Dialog.Description
                className={description ? 'mt-0.5 text-xs leading-relaxed' : 'sr-only'}
                style={{ color: 'var(--text-muted)' }}
              >
                {description ?? title}
              </Dialog.Description>
            </div>
            <Dialog.Close
              aria-label={t('common.close')}
              title={t('common.close')}
              className="shrink-0 cursor-pointer rounded-md p-1 transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              style={{ color: 'var(--text-muted)' }}
            >
              <X className="h-4 w-4" />
            </Dialog.Close>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
            {children}
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
