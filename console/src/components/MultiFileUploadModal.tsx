import { retentionInputsChanged } from '../lib/retentionRevision';
import { useRef, useState, type DragEvent } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import {
  FileUp,
  RotateCcw,
  Trash2,
  Upload,
  X,
  XCircle,
} from 'lucide-react';
import { formatBytes, getStoredToken } from '../lib/api';
import { useI18n } from '../lib/i18n';
import {
  normalizeTargetPath,
  UploadCanceledError,
  UploadFailedError,
  uploadFileWithProgress,
} from '../lib/upload';
import { Button } from './ui/Button';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';
import { StatusBadge, type StatusTone } from './ui/StatusBadge';
import { useToast } from './ui/Toast';

type UploadItemStatus = 'queued' | 'uploading' | 'done' | 'canceled' | 'failed';

interface UploadQueueItem {
  id: string;
  file: File;
  targetPath: string;
  customPath: boolean;
  status: UploadItemStatus;
  loaded: number;
  total: number;
  percent: number;
  error?: string;
  requestId?: string;
}

const MAX_CONCURRENCY = 2;

export function MultiFileUploadModal({
  open,
  onOpenChange,
  repoId,
  repoName,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  repoId: string;
  repoName: string;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const xhrMapRef = useRef<Map<string, XMLHttpRequest>>(new Map());

  const [prefix, setPrefix] = useState('');
  const [dragging, setDragging] = useState(false);
  const [items, setItems] = useState<UploadQueueItem[]>([]);
  const [running, setRunning] = useState(false);

  const addFiles = (fileList: FileList | File[]) => {
    const incoming = Array.from(fileList);
    if (incoming.length === 0) return;
    setItems((prev) => [
      ...prev,
      ...incoming.map((file) => ({
        id: `${Date.now()}-${Math.random().toString(36).slice(2, 9)}`,
        file,
        targetPath: normalizeTargetPath(prefix, file.name),
        customPath: false,
        status: 'queued' as const,
        loaded: 0,
        total: file.size,
        percent: 0,
      })),
    ]);
  };

  const handlePrefixChange = (nextPrefix: string) => {
    setPrefix(nextPrefix);
    setItems((prev) =>
      prev.map((item) =>
        item.status === 'queued' && !item.customPath
          ? { ...item, targetPath: normalizeTargetPath(nextPrefix, item.file.name) }
          : item,
      ),
    );
  };

  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setDragging(false);
    if (e.dataTransfer.files?.length) {
      addFiles(e.dataTransfer.files);
    }
  };

  const updateItem = (id: string, patch: Partial<UploadQueueItem>) => {
    setItems((prev) => prev.map((it) => (it.id === id ? { ...it, ...patch } : it)));
  };

  const cancelItem = (id: string) => {
    const xhr = xhrMapRef.current.get(id);
    if (xhr) {
      xhr.abort();
      xhrMapRef.current.delete(id);
    } else {
      updateItem(id, { status: 'canceled' });
    }
  };

  const removeItem = (id: string) => {
    const xhr = xhrMapRef.current.get(id);
    if (xhr) {
      xhr.abort();
      xhrMapRef.current.delete(id);
    }
    setItems((prev) => prev.filter((it) => it.id !== id));
  };

  const runSingleUpload = async (item: UploadQueueItem): Promise<'done' | 'failed' | 'canceled'> => {
    const token = getStoredToken();
    const resolvedPath = item.targetPath.trim().replace(/^\/+/, '') || item.file.name;
    updateItem(item.id, {
      status: 'uploading',
      loaded: 0,
      total: item.file.size,
      percent: 0,
      error: undefined,
      requestId: undefined,
    });

    try {
      await uploadFileWithProgress({
        repoName,
        targetPath: resolvedPath,
        file: item.file,
        token,
        onXhr: (xhr) => {
          xhrMapRef.current.set(item.id, xhr);
        },
        onProgress: ({ loaded, total, percent }) => {
          updateItem(item.id, { loaded, total, percent });
        },
      });
      xhrMapRef.current.delete(item.id);
      updateItem(item.id, { status: 'done', loaded: item.file.size, total: item.file.size, percent: 100 });
      return 'done';
    } catch (err) {
      xhrMapRef.current.delete(item.id);
      if (err instanceof UploadCanceledError) {
        updateItem(item.id, { status: 'canceled' });
        return 'canceled';
      }
      if (err instanceof UploadFailedError) {
        updateItem(item.id, {
          status: 'failed',
          error: err.message,
          requestId: err.requestId,
        });
        return 'failed';
      }
      updateItem(item.id, {
        status: 'failed',
        error: err instanceof Error ? err.message : 'Upload failed',
      });
      return 'failed';
    }
  };

  const startBatchUpload = async (targetItems?: UploadQueueItem[]) => {
    const queue = targetItems ?? items.filter((it) => it.status === 'queued');
    if (queue.length === 0 || running) return;
    setRunning(true);

    let doneCount = 0;
    let failedCount = 0;
    let cursor = 0;

    const worker = async () => {
      while (cursor < queue.length) {
        const current = queue[cursor++];
        if (!current) break;
        const outcome = await runSingleUpload(current);
        if (outcome === 'done') doneCount++;
        else if (outcome === 'failed') failedCount++;
      }
    };

    const workers = Array.from({ length: Math.min(MAX_CONCURRENCY, queue.length) }, () => worker());
    await Promise.all(workers);

    setRunning(false);

    if (doneCount > 0) {
      retentionInputsChanged(qc, repoId);
      void qc.invalidateQueries({ queryKey: ['repository', repoId] });
      void qc.invalidateQueries({ queryKey: ['repositories'] });
    }
    if (doneCount > 0 && failedCount === 0) {
      toast.success(t('upload.summaryToast', { done: doneCount }));
    } else if (doneCount > 0 && failedCount > 0) {
      toast.info(t('upload.summaryPartialToast', { done: doneCount, failed: failedCount }));
    } else if (failedCount > 0) {
      toast.error(t('upload.statusFailed'));
    }
  };

  const retrySingle = (item: UploadQueueItem) => {
    if (running) return;
    void startBatchUpload([item]);
  };

  const handleModalOpenChange = (nextOpen: boolean) => {
    if (!nextOpen) {
      for (const xhr of xhrMapRef.current.values()) {
        xhr.abort();
      }
      xhrMapRef.current.clear();
      setRunning(false);
    }
    onOpenChange(nextOpen);
  };

  const queuedCount = items.filter((it) => it.status === 'queued').length;
  const finishedCount = items.filter((it) => it.status === 'done' || it.status === 'canceled').length;

  const statusMeta = (status: UploadItemStatus): { tone: StatusTone; label: string } => {
    switch (status) {
      case 'uploading':
        return { tone: 'info', label: t('upload.statusUploading') };
      case 'done':
        return { tone: 'success', label: t('upload.statusDone') };
      case 'canceled':
        return { tone: 'warning', label: t('upload.statusCanceled') };
      case 'failed':
        return { tone: 'danger', label: t('upload.statusFailed') };
      case 'queued':
      default:
        return { tone: 'neutral', label: t('upload.statusQueued') };
    }
  };

  return (
    <Modal
      open={open}
      onOpenChange={handleModalOpenChange}
      title={`${t('upload.modalTitle')} · ${repoName}`}
      description={t('upload.modalDesc')}
      size="lg"
    >
      <div className="space-y-4">
        <TextInput
          label={t('upload.prefixLabel')}
          value={prefix}
          onChange={handlePrefixChange}
          placeholder={t('upload.prefixPlaceholder')}
        />

        {/* Multi-file Drag & Drop Zone */}
        <div>
          <input
            ref={fileInputRef}
            type="file"
            multiple
            className="hidden"
            onChange={(e) => {
              if (e.target.files) addFiles(e.target.files);
              e.target.value = '';
            }}
          />
          <div
            role="button"
            tabIndex={0}
            onClick={() => fileInputRef.current?.click()}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault();
                fileInputRef.current?.click();
              }
            }}
            onDragOver={(e) => {
              e.preventDefault();
              setDragging(true);
            }}
            onDragLeave={() => setDragging(false)}
            onDrop={handleDrop}
            className="flex cursor-pointer flex-col items-center justify-center rounded-lg border border-dashed px-4 py-6 text-center transition-colors hover:bg-[var(--bg-hover)]"
            style={{
              backgroundColor: dragging ? 'var(--accent-soft)' : 'var(--bg-subtle)',
              borderColor: dragging ? 'var(--accent)' : 'var(--border-strong)',
            }}
          >
            <span
              className="mb-2 flex h-9 w-9 items-center justify-center rounded-lg border"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--accent)',
              }}
            >
              <FileUp className="h-4 w-4" />
            </span>
            <div className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
              {t('upload.dropzoneTitle')}
            </div>
            <div className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
              {t('upload.dropzoneHint')}
            </div>
          </div>
        </div>

        {/* Upload Queue */}
        {items.length > 0 && (
          <div className="space-y-2">
            <div className="flex items-center justify-between text-xs">
              <span className="font-medium" style={{ color: 'var(--text-secondary)' }}>
                {t('upload.queueTitle', { count: items.length })}
              </span>
              {finishedCount > 0 && !running && (
                <button
                  type="button"
                  onClick={() =>
                    setItems((prev) => prev.filter((it) => it.status !== 'done' && it.status !== 'canceled'))
                  }
                  className="cursor-pointer text-[11px] font-medium hover:underline"
                  style={{ color: 'var(--accent-text)' }}
                >
                  {t('upload.clearFinished')}
                </button>
              )}
            </div>

            <div
              className="max-h-64 divide-y overflow-y-auto rounded-lg border"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
            >
              {items.map((it) => {
                const meta = statusMeta(it.status);
                const canEditPath = it.status === 'queued' || it.status === 'failed' || it.status === 'canceled';
                return (
                  <div
                    key={it.id}
                    className="space-y-2 px-3.5 py-2.5 text-xs"
                    style={{ borderColor: 'var(--border-subtle)' }}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-2">
                        <span className="truncate font-medium" style={{ color: 'var(--text-primary)' }} title={it.file.name}>
                          {it.file.name}
                        </span>
                        <span className="tabular-nums shrink-0 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {formatBytes(it.file.size)}
                        </span>
                      </div>

                      <div className="flex shrink-0 items-center gap-1.5">
                        <StatusBadge tone={meta.tone} pulse={it.status === 'uploading'}>
                          {meta.label}
                        </StatusBadge>
                        {it.status === 'uploading' && (
                          <button
                            type="button"
                            onClick={() => cancelItem(it.id)}
                            aria-label={t('upload.cancelFile')}
                            title={t('upload.cancelFile')}
                            className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                            style={{ color: 'var(--text-muted)' }}
                          >
                            <XCircle className="h-3.5 w-3.5" />
                          </button>
                        )}
                        {(it.status === 'failed' || it.status === 'canceled') && !running && (
                          <button
                            type="button"
                            onClick={() => retrySingle(it)}
                            aria-label={t('upload.retryFile')}
                            title={t('upload.retryFile')}
                            className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--bg-hover)]"
                            style={{ color: 'var(--accent-text)' }}
                          >
                            <RotateCcw className="h-3.5 w-3.5" />
                          </button>
                        )}
                        {it.status !== 'uploading' && (
                          <button
                            type="button"
                            onClick={() => removeItem(it.id)}
                            aria-label={t('upload.removeFile')}
                            title={t('upload.removeFile')}
                            className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                            style={{ color: 'var(--text-muted)' }}
                          >
                            {it.status === 'done' ? <X className="h-3.5 w-3.5" /> : <Trash2 className="h-3.5 w-3.5" />}
                          </button>
                        )}
                      </div>
                    </div>

                    {canEditPath ? (
                      <input
                        type="text"
                        value={it.targetPath}
                        onChange={(e) =>
                          updateItem(it.id, { targetPath: e.target.value, customPath: true })
                        }
                        placeholder={t('upload.targetPathPlaceholder')}
                        aria-label={t('upload.targetPathPlaceholder')}
                        className="h-7 w-full rounded border px-2 font-mono text-[11px] outline-none focus:border-[var(--accent)]"
                        style={{
                          backgroundColor: 'var(--bg-subtle)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      />
                    ) : (
                      <div className="truncate font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        /{it.targetPath}
                      </div>
                    )}

                    {(it.status === 'uploading' || it.status === 'done') && (
                      <div className="space-y-1">
                        <div
                          className="h-1.5 w-full overflow-hidden rounded-full"
                          style={{ backgroundColor: 'var(--bg-active)' }}
                        >
                          <div
                            className="h-full rounded-full transition-all"
                            style={{
                              width: `${it.percent}%`,
                              backgroundColor:
                                it.status === 'done' ? 'var(--status-success-base)' : 'var(--accent)',
                            }}
                          />
                        </div>
                        <div className="flex items-center justify-between font-mono text-[10px] tabular-nums" style={{ color: 'var(--text-muted)' }}>
                          <span>
                            {formatBytes(it.loaded)} / {formatBytes(it.total)}
                          </span>
                          <span>{it.percent}%</span>
                        </div>
                      </div>
                    )}

                    {it.status === 'failed' && it.error && (
                      <div
                        className="rounded border px-2 py-1 text-[11px]"
                        style={{
                          backgroundColor: 'var(--status-danger-bg)',
                          borderColor: 'var(--status-danger-border)',
                          color: 'var(--status-danger-text)',
                        }}
                      >
                        <div>{it.error}</div>
                        {it.requestId && (
                          <div className="mt-0.5 font-mono text-[10px] opacity-80">
                            requestId: {it.requestId}
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        )}

        {/* Footer Actions */}
        <div className="flex justify-end gap-2 border-t pt-3" style={{ borderColor: 'var(--border-subtle)' }}>
          <Button type="button" variant="secondary" onClick={() => handleModalOpenChange(false)}>
            {t('common.close')}
          </Button>
          <Button
            type="button"
            variant="primary"
            disabled={queuedCount === 0 || running}
            onClick={() => void startBatchUpload()}
          >
            <Upload className="h-3.5 w-3.5" />
            {running ? t('upload.uploading') : t('upload.startAll', { count: queuedCount })}
          </Button>
        </div>
      </div>
    </Modal>
  );
}
