import type { ReactNode } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { X } from 'lucide-react';
import { useI18n } from '../../lib/i18n';

export interface ModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: string;
  size?: 'sm' | 'md' | 'lg' | 'xl' | '2xl';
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
  const maxWidthCls =
    size === 'sm'
      ? 'max-w-sm'
      : size === 'lg'
        ? 'max-w-xl'
        : size === 'xl'
          ? 'max-w-2xl'
          : size === '2xl'
            ? 'max-w-3xl'
            : 'max-w-md';

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-black/45" />
        <Dialog.Content
          className={`lin-dialog fixed top-1/2 left-1/2 z-50 max-h-[88vh] w-[calc(100vw-2rem)] ${maxWidthCls} -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-xl p-5`}
        >
          <div className="mb-4 flex items-start justify-between gap-3">
            <div className="min-w-0">
              <Dialog.Title className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                {title}
              </Dialog.Title>
              <Dialog.Description
                className={description ? 'mt-0.5 text-xs' : 'sr-only'}
                style={{ color: 'var(--text-muted)' }}
              >
                {description ?? title}
              </Dialog.Description>
            </div>
            <Dialog.Close
              aria-label={t('common.close')}
              title={t('common.close')}
              className="shrink-0 cursor-pointer rounded p-1 transition-colors hover:bg-[var(--bg-hover)]"
              style={{ color: 'var(--text-muted)' }}
            >
              <X className="h-4 w-4" />
            </Dialog.Close>
          </div>
          {children}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
