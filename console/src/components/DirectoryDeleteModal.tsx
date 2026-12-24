import { retentionInputsChanged } from '../lib/retentionRevision';
import { useEffect, useState, type FormEvent } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { AlertTriangle, FolderX, Loader2, RefreshCw, ShieldAlert } from 'lucide-react';
import { deleteRepositoryDirectory, previewDirectoryDelete } from '../client/sdk.gen';
import type { DeleteDirectoryRequest, DirectoryDeletePreviewResponse, DirectoryDeleteResponse } from '../client/types.gen';
import { Button } from './ui/Button';
import { CopyButton } from './ui/CopyButton';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';
import { useToast } from './ui/Toast';
import { ApiError, formatBytes, unwrap } from '../lib/api';
import { extractErrorInfo } from '../lib/clipboard';
import { useI18n } from '../lib/i18n';
import {
  buildDeleteDirectoryBody,
  canConfirmDirectoryDelete,
  isDirectoryDeletePreviewBlocked,
} from '../lib/m3Payloads';

export interface DirectoryDeleteModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  repoId: string;
  repoName: string;
  prefix: string | null;
  onDeleted: (result: DirectoryDeleteResponse) => void;
}

export function DirectoryDeleteModal({
  open,
  onOpenChange,
  repoId,
  repoName,
  prefix,
  onDeleted,
}: DirectoryDeleteModalProps) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [preview, setPreview] = useState<DirectoryDeletePreviewResponse | null>(null);
  const [previewError, setPreviewError] = useState<{ status: number; message: string; requestId?: string } | null>(
    null,
  );
  const [confirmPrefix, setConfirmPrefix] = useState('');
  const [deleteError, setDeleteError] = useState<{ status: number; message: string; requestId?: string } | null>(null);

  const previewMut = useMutation({
    mutationFn: async (targetPrefix: string) =>
      unwrap(
        await previewDirectoryDelete({
          path: { id: repoId },
          body: { prefix: targetPrefix },
        }),
      ),
    onMutate: () => {
      setPreviewError(null);
      setDeleteError(null);
    },
    onSuccess: (res) => {
      setPreview(res);
      setPreviewError(null);
    },
    onError: (err) => {
      setPreview(null);
      const info = extractErrorInfo(err, t('toast.errorFallback'));
      const status = err instanceof ApiError ? err.status : 0;
      setPreviewError({ status, message: info.message, requestId: info.requestId });
    },
  });

  const deleteMut = useMutation({
    mutationFn: async (body: DeleteDirectoryRequest) =>
      unwrap(
        await deleteRepositoryDirectory({
          path: { id: repoId },
          body,
        }),
      ),
    onMutate: () => {
      setDeleteError(null);
    },
    onSuccess: (res, body) => {
      toast.success(
        body.recoveryDays ? t('recovery.moved', { days: body.recoveryDays }) : t('dirDelete.toastSuccess', {
          prefix: res.prefix,
          count: res.deletedCount,
          bytes: formatBytes(res.deletedBytes),
        }),
      );
      retentionInputsChanged(qc, repoId);
      void qc.invalidateQueries({ queryKey: ['repository', repoId] });
      void qc.invalidateQueries({ queryKey: ['repositories'] });
      void qc.invalidateQueries({ queryKey: ['search'] });
      onDeleted(res);
      onOpenChange(false);
    },
    onError: (err) => {
      const info = extractErrorInfo(err, t('toast.errorFallback'));
      const status = err instanceof ApiError ? err.status : 0;
      setDeleteError({ status, message: info.message, requestId: info.requestId });
    },
  });

  useEffect(() => {
    if (!open || !prefix) {
      setPreview(null);
      setPreviewError(null);
      setDeleteError(null);
      setConfirmPrefix('');
      return;
    }
    setPreview(null);
    setPreviewError(null);
    setDeleteError(null);
    setConfirmPrefix('');
    previewMut.mutate(prefix);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, prefix, repoId]);

  const blocked = isDirectoryDeletePreviewBlocked(preview);
  const canSubmit = canConfirmDirectoryDelete(preview, confirmPrefix) && !deleteMut.isPending && !previewMut.isPending && !deleteError && !!preview?.matchedCount;
  const samplePaths = preview?.samplePaths ?? [];

  const handleRePreview = () => {
    if (!prefix) return;
    setConfirmPrefix('');
    setDeleteError(null);
    previewMut.mutate(prefix);
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body = buildDeleteDirectoryBody(preview, confirmPrefix);
    if (!body || !canSubmit) return;
    deleteMut.mutate(body);
  };

  return (
    <Modal
      open={open}
      onOpenChange={(next) => {
        if (!deleteMut.isPending) onOpenChange(next);
      }}
      title={`${t('dirDelete.modalTitle')} · ${repoName}`}
      description={t('dirDelete.modalDesc')}
      size="xl"
    >
      <form onSubmit={handleSubmit} className="space-y-4">
        {previewMut.isPending ? (
          <div
            className="flex items-center gap-2 rounded-lg border px-4 py-6 text-xs"
            style={{
              borderColor: 'var(--border-subtle)',
              backgroundColor: 'var(--bg-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            <Loader2 className="h-4 w-4 motion-safe:animate-spin shrink-0" style={{ color: 'var(--accent)' }} />
            <span>{t('dirDelete.previewLoading')}</span>
          </div>
        ) : previewError ? (
          <div
            role="alert"
            className="space-y-2 rounded-lg border p-4 text-xs"
            style={{
              backgroundColor: 'var(--status-danger-bg)',
              borderColor: 'var(--status-danger-border)',
              color: 'var(--status-danger-text)',
            }}
          >
            <div className="flex items-center gap-2 font-semibold">
              <ShieldAlert className="h-4 w-4 shrink-0" />
              <span>
                {previewError.status === 403 ? t('dirDelete.forbiddenTitle') : t('toast.errorTitle')}
              </span>
            </div>
            <p className="leading-relaxed" style={{ color: 'var(--text-primary)' }}>
              {previewError.message}
            </p>
            {previewError.requestId && (
              <div className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('dirDelete.requestIdLabel', { id: previewError.requestId })}
              </div>
            )}
            <div className="pt-1">
              <Button type="button" size="sm" variant="secondary" onClick={handleRePreview}>
                <RefreshCw className="h-3.5 w-3.5" />
                {t('dirDelete.repreviewBtn')}
              </Button>
            </div>
          </div>
        ) : preview ? (
          <>
            {/* Normalized Prefix Header */}
            <div
              className="rounded-lg border px-3.5 py-2.5"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
            >
              <div className="text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                {t('dirDelete.prefixLabel')}
              </div>
              <div className="mt-1 flex items-center justify-between gap-2">
                <code className="break-all font-mono text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {preview.prefix}
                </code>
                <CopyButton value={preview.prefix} />
              </div>
            </div>

            {/* 3-Metric Preview Summary Strip */}
            <div
              className="grid grid-cols-3 divide-x overflow-hidden rounded-lg border"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
            >
              <div className="px-3.5 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {t('dirDelete.statMatched')}
                </div>
                <div
                  className="tabular-nums mt-0.5 text-base font-semibold"
                  style={{ color: 'var(--text-primary)' }}
                >
                  {preview.matchedCount.toLocaleString()}
                </div>
              </div>
              <div className="px-3.5 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {t('dirDelete.statLogicalBytes')}
                </div>
                <div
                  className="tabular-nums mt-0.5 text-base font-semibold"
                  style={{ color: 'var(--text-primary)' }}
                >
                  {formatBytes(preview.totalBytes)}
                </div>
              </div>
              <div className="px-3.5 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {t('dirDelete.statDenied')}
                </div>
                <div
                  className="tabular-nums mt-0.5 text-base font-semibold"
                  style={{
                    color:
                      preview.deniedCount > 0 || !preview.allowed
                        ? 'var(--status-danger-text)'
                        : 'var(--status-success-text)',
                  }}
                >
                  {preview.deniedCount.toLocaleString()}
                </div>
              </div>
            </div>

            <p className="text-[11px] leading-relaxed" style={{ color: 'var(--text-muted)' }}>
              {Boolean(preview.companionCount) && <span className="mr-1 font-medium text-[var(--text-primary)]">{t('dirDelete.companions', { count: preview.companionCount ?? 0 })}</span>}
              {preview.recoveryDays ? t('recovery.manualHint', { days: preview.recoveryDays }) : t('dirDelete.gcFootnote')}
            </p>

            {/* Blocked Banner (CSEL / Write Policy DENY / Scoped Grant) */}
            {blocked && (
              <div
                role="alert"
                className="flex items-start gap-2.5 rounded-lg border px-3.5 py-3 text-xs"
                style={{
                  backgroundColor: 'var(--status-danger-bg)',
                  borderColor: 'var(--status-danger-border)',
                  color: 'var(--status-danger-text)',
                }}
              >
                <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />
                <div className="space-y-1">
                  <div className="font-semibold">{t('dirDelete.blockedTitle')}</div>
                  <div className="leading-relaxed" style={{ color: 'var(--text-primary)' }}>
                    {preview.deniedCount > 0
                      ? t('dirDelete.blockedDeniedCount', { count: preview.deniedCount })
                      : t('dirDelete.blockedPolicyOnly')}
                  </div>
                </div>
              </div>
            )}

            {/* Deletable Sample Paths */}
            <div
              className="overflow-hidden rounded-lg border"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
            >
              <div
                className="border-b px-3.5 py-2 text-[11px] font-medium"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-secondary)',
                }}
              >
                {t('dirDelete.sampleHeader', { total: preview.matchedCount })}
              </div>
              {samplePaths.length === 0 ? (
                <div className="px-3.5 py-3 text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('dirDelete.sampleEmpty')}
                </div>
              ) : (
                <div
                  className="max-h-40 divide-y overflow-y-auto font-mono text-[11px]"
                  style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-code)' }}
                >
                  {samplePaths.map((samplePath) => (
                    <div
                      key={samplePath}
                      className="truncate px-3.5 py-1.5"
                      style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-code)' }}
                      title={samplePath}
                    >
                      {samplePath}
                    </div>
                  ))}
                </div>
              )}
            </div>

            {/* Phase 2: Exact Prefix Confirmation */}
            <div
              className="space-y-2 rounded-lg border p-3.5"
              style={{
                borderColor: blocked ? 'var(--border-subtle)' : 'var(--status-danger-border)',
                backgroundColor: 'var(--bg-subtle)',
              }}
            >
              <div className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                <AlertTriangle
                  className="h-3.5 w-3.5 shrink-0"
                  style={{ color: blocked ? 'var(--text-muted)' : 'var(--status-danger-text)' }}
                />
                <span>{t('dirDelete.confirmLabel')}</span>
              </div>
              <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('dirDelete.confirmHint')}{' '}
                <code className="font-mono font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {preview.prefix}
                </code>
              </p>
              <TextInput
                value={confirmPrefix}
                onChange={setConfirmPrefix}
                disabled={blocked || deleteMut.isPending}
                placeholder={preview.prefix}
              />
              {!blocked && confirmPrefix.length > 0 && confirmPrefix !== preview.prefix && (
                <div className="text-[11px]" style={{ color: 'var(--status-danger-text)' }}>
                  {t('dirDelete.confirmMismatch')}
                </div>
              )}
            </div>

            {/* Delete Execution Error */}
            {deleteError && (
              <div
                role="alert"
                className="flex flex-wrap items-start justify-between gap-2 rounded-lg border px-3.5 py-3 text-xs"
                style={{
                  backgroundColor: 'var(--status-danger-bg)',
                  borderColor: 'var(--status-danger-border)',
                  color: 'var(--status-danger-text)',
                }}
              >
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="font-semibold">{deleteError.message}</div>
                  {deleteError.requestId && (
                    <div className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {t('dirDelete.requestIdLabel', { id: deleteError.requestId })}
                    </div>
                  )}
                </div>
                <Button type="button" size="sm" variant="secondary" onClick={handleRePreview}>
                  <RefreshCw className="h-3.5 w-3.5" />
                  {t('dirDelete.repreviewBtn')}
                </Button>
              </div>
            )}
          </>
        ) : null}

        <div className="flex items-center justify-between gap-2 pt-1">
          <div>
            {preview && !previewMut.isPending && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={deleteMut.isPending}
                onClick={handleRePreview}
              >
                <RefreshCw className="h-3.5 w-3.5" />
                {t('dirDelete.repreviewBtn')}
              </Button>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="secondary"
              disabled={deleteMut.isPending}
              onClick={() => onOpenChange(false)}
            >
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="danger" disabled={!canSubmit}>
              <FolderX className="h-3.5 w-3.5" />
              {deleteMut.isPending ? t('dirDelete.submitting') : t(preview?.recoveryDays ? 'recovery.move' : 'dirDelete.submitBtn')}
            </Button>
          </div>
        </div>
      </form>
    </Modal>
  );
}
