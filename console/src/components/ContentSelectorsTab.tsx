import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  AlertTriangle,
  Code2,
  Filter,
  Pencil,
  Play,
  Plus,
  Search,
  Trash2,
  X,
} from 'lucide-react';
import {
  createContentSelector,
  deleteContentSelector,
  listContentSelectors,
  previewContentSelector,
  updateContentSelector,
} from '../client/sdk.gen';
import type { ContentSelector, SelectorPreview } from '../client/types.gen';
import { ApiError, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { buildContentSelectorInput, buildSelectorPreviewRequest } from '../lib/m2Payloads';
import { useRepositoryDirectory } from '../lib/repositoryQueries';
import { Button } from './ui/Button';
import { ConfirmDialog } from './ui/ConfirmDialog';
import { CopyButton } from './ui/CopyButton';
import { EmptyState } from './ui/EmptyState';
import { ErrorState } from './ui/ErrorState';
import { FormatIcon } from './ui/FormatIcon';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';
import { AppSelect } from './ui/Select';
import { StatusBadge } from './ui/StatusBadge';
import { TableSkeleton } from './ui/TableSkeleton';
import { Textarea } from './ui/Textarea';
import { useToast } from './ui/Toast';

const CSEL_EXAMPLES = [
  'format == "maven2" and path =^ "/com/example/"',
  'format == "npm" and path =~ "^/@acme/.*"',
  'path =^ "/releases/" and path != "/releases/internal/"',
] as const;

export function ContentSelectorsTab() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<ContentSelector | null>(null);
  const [pendingDelete, setPendingDelete] = useState<ContentSelector | null>(null);
  const [deleteConflict, setDeleteConflict] = useState<{
    name: string;
    detail: string;
    references: string[];
  } | null>(null);

  const selectorsQuery = useQuery({
    queryKey: ['security', 'content-selectors'],
    queryFn: async () => unwrap(await listContentSelectors()),
  });

  const reposQuery = useRepositoryDirectory();

  const deleteMut = useMutation({
    mutationFn: async (selector: ContentSelector) => {
      setDeleteConflict(null);
      await unwrapVoid(await deleteContentSelector({ path: { id: selector.id } }));
      return selector;
    },
    onSuccess: () => {
      setPendingDelete(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['security', 'content-selectors'] });
    },
    onError: (err, selector) => {
      setPendingDelete(null);
      if (err instanceof ApiError && err.status === 409) {
        setDeleteConflict({
          name: selector.name,
          detail: err.message,
          references: err.references,
        });
      }
      toast.apiError(err);
    },
  });

  const selectors = selectorsQuery.data?.items ?? [];
  const repos = reposQuery.data?.items ?? [];

  const openCreate = () => {
    setEditing(null);
    setDialogOpen(true);
  };

  const openEdit = (selector: ContentSelector) => {
    setEditing(selector);
    setDialogOpen(true);
  };

  return (
    <div className="max-w-5xl space-y-4 px-6 py-5">
      {deleteConflict && (
        <div
          role="alert"
          className="rounded-lg border px-4 py-3 text-xs"
          style={{
            backgroundColor: 'var(--status-warning-bg)',
            borderColor: 'var(--status-warning-border)',
            color: 'var(--status-warning-text)',
          }}
        >
          <div className="flex items-start justify-between gap-3">
            <div className="flex items-start gap-2">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
              <div className="space-y-1">
                <div className="font-semibold">
                  {t('selector.deleteConflictTitle')} ({deleteConflict.name})
                </div>
                <p className="opacity-90">{t('selector.deleteConflictBody')}</p>
                {deleteConflict.references.length > 0 && (
                  <div className="flex flex-wrap gap-1.5 pt-0.5">
                    {deleteConflict.references.map((ref) => (
                      <span
                        key={ref}
                        className="rounded border px-1.5 py-0.5 font-mono text-[11px]"
                        style={{
                          backgroundColor: 'var(--bg-surface)',
                          borderColor: 'var(--status-warning-border)',
                          color: 'var(--text-primary)',
                        }}
                      >
                        {ref}
                      </span>
                    ))}
                  </div>
                )}
              </div>
            </div>
            <button
              type="button"
              onClick={() => setDeleteConflict(null)}
              aria-label={t('common.close')}
              className="cursor-pointer rounded p-0.5 hover:bg-[var(--bg-hover)]"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      )}

      <section
        className="overflow-hidden rounded-lg border"
        style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
      >
        <div
          className="flex flex-wrap items-center justify-between gap-2 border-b px-5 py-2.5"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <div>
            <span
              className="flex items-center gap-1.5 text-xs font-medium"
              style={{ color: 'var(--text-secondary)' }}
            >
              <Filter className="h-3.5 w-3.5" />
              {t('selector.title')} ({selectors.length})
            </span>
            <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
              {t('selector.subtitle')}
            </p>
          </div>
          <Button size="sm" variant="primary" onClick={openCreate}>
            <Plus className="h-3.5 w-3.5" />
            {t('selector.new')}
          </Button>
        </div>

        {selectorsQuery.isError ? (
          <ErrorState error={selectorsQuery.error} onRetry={() => void selectorsQuery.refetch()} />
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead
                className="border-b text-[11px] font-medium uppercase tracking-wider"
                style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
              >
                <tr>
                  <th className="whitespace-nowrap px-5 py-2.5">{t('selector.colName')}</th>
                  <th className="whitespace-nowrap px-4 py-2.5">{t('selector.colExpression')}</th>
                  <th className="hidden whitespace-nowrap px-4 py-2.5 md:table-cell">
                    {t('selector.colUpdated')}
                  </th>
                  <th className="whitespace-nowrap px-5 py-2.5 text-right">{t('repos.colActions')}</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {selectorsQuery.isLoading ? (
                  <TableSkeleton rows={3} columns={4} />
                ) : selectors.length === 0 ? (
                  <tr>
                    <td colSpan={4}>
                      <EmptyState
                        icon={<Filter className="h-4 w-4" />}
                        title={t('selector.empty')}
                        description={t('selector.emptyDesc')}
                        action={
                          <Button size="sm" variant="primary" onClick={openCreate}>
                            <Plus className="h-3.5 w-3.5" />
                            {t('selector.new')}
                          </Button>
                        }
                      />
                    </td>
                  </tr>
                ) : (
                  selectors.map((sel) => (
                    <tr key={sel.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                      <td className="px-5 py-3 align-top">
                        <div className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                          {sel.name}
                        </div>
                        {sel.description && (
                          <div className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {sel.description}
                          </div>
                        )}
                      </td>
                      <td className="max-w-md px-4 py-3 align-top">
                        <div className="inline-flex max-w-full items-center gap-1.5">
                          <code
                            className="block truncate rounded border px-2 py-0.5 font-mono text-[11px]"
                            style={{
                              backgroundColor: 'var(--bg-code)',
                              borderColor: 'var(--border-subtle)',
                              color: 'var(--text-code)',
                            }}
                            title={sel.expression}
                          >
                            {sel.expression}
                          </code>
                          <CopyButton value={sel.expression} />
                        </div>
                      </td>
                      <td
                        className="tabular-nums hidden whitespace-nowrap px-4 py-3 align-top md:table-cell"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        {formatDate(sel.updatedAt)}
                      </td>
                      <td className="whitespace-nowrap px-5 py-3 text-right align-top">
                        <div className="inline-flex items-center gap-1">
                          <Button
                            size="sm"
                            variant="secondary"
                            onClick={() => openEdit(sel)}
                            aria-label={t('selector.edit')}
                            title={t('selector.edit')}
                          >
                            <Pencil className="h-3 w-3" />
                          </Button>
                          <button
                            type="button"
                            onClick={() => setPendingDelete(sel)}
                            className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                            style={{ color: 'var(--text-muted)' }}
                            title={t('common.delete')}
                            aria-label={t('common.delete')}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <ContentSelectorDialog
        key={editing?.id ?? (dialogOpen ? 'create-open' : 'create-closed')}
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        initial={editing}
        repositories={repos}
        onSaved={(wasEdit) => {
          setDialogOpen(false);
          toast.success(wasEdit ? t('toast.saved') : t('toast.created'));
          void qc.invalidateQueries({ queryKey: ['security', 'content-selectors'] });
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingDelete)}
        onOpenChange={(open) => {
          if (!open) setPendingDelete(null);
        }}
        title={t('confirm.deleteSelectorTitle')}
        description={t('confirm.deleteSelectorDesc')}
        targetName={pendingDelete?.name}
        confirmLabel={t('common.delete')}
        loading={deleteMut.isPending}
        onConfirm={() => {
          if (pendingDelete) deleteMut.mutate(pendingDelete);
        }}
      />
    </div>
  );
}

function ContentSelectorDialog({
  open,
  onOpenChange,
  initial,
  repositories,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  initial: ContentSelector | null;
  repositories: { id: string; name: string; format: string; type: string }[];
  onSaved: (wasEdit: boolean) => void;
}) {
  const { t } = useI18n();
  const isEdit = Boolean(initial);

  const [name, setName] = useState(initial?.name ?? '');
  const [description, setDescription] = useState(initial?.description ?? '');
  const [expression, setExpression] = useState(initial?.expression ?? '');
  const [previewRepoId, setPreviewRepoId] = useState(repositories[0]?.id ?? '');
  const [previewResult, setPreviewResult] = useState<SelectorPreview | null>(null);
  const [previewError, setPreviewError] = useState('');

  const saveMut = useMutation({
    mutationFn: async () => {
      const body = buildContentSelectorInput({ name, description, expression });
      if (isEdit && initial) {
        return unwrap(await updateContentSelector({ path: { id: initial.id }, body }));
      }
      return unwrap(await createContentSelector({ body }));
    },
    onSuccess: () => onSaved(isEdit),
  });

  const previewMut = useMutation({
    mutationFn: async () => {
      setPreviewError('');
      return unwrap(
        await previewContentSelector({
          body: buildSelectorPreviewRequest({
            repositoryId: previewRepoId,
            expression,
          }),
        }),
      );
    },
    onSuccess: (res) => {
      setPreviewResult(res);
    },
    onError: (err) => {
      setPreviewResult(null);
      setPreviewError(err.message);
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim() || !expression.trim()) return;
    saveMut.mutate();
  };

  const previewItems = previewResult?.items ?? [];

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={isEdit ? t('selector.edit') : t('selector.new')}
      size="xl"
    >
      <form onSubmit={handleSubmit} className="space-y-4">
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <TextInput
            label={t('selector.fieldName')}
            value={name}
            onChange={setName}
            required
            placeholder="maven-corp-releases"
          />
          <TextInput
            label={t('selector.fieldDesc')}
            value={description}
            onChange={setDescription}
            placeholder="..."
          />
        </div>

        <Textarea
          label={t('selector.fieldExpression')}
          value={expression}
          onChange={(val) => {
            setExpression(val);
            setPreviewError('');
          }}
          rows={3}
          mono
          required
          placeholder='format == "maven2" and path =^ "/com/example/"'
        />

        {/* Portable CSEL Quick Reference */}
        <div
          className="rounded-md border px-3 py-2.5 text-[11px]"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          <div className="mb-1 flex items-center gap-1.5 font-medium" style={{ color: 'var(--text-primary)' }}>
            <Code2 className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
            <span>{t('selector.syntaxTitle')}</span>
          </div>
          <p className="leading-relaxed" style={{ color: 'var(--text-muted)' }}>
            {t('selector.syntaxHelp')}
          </p>
          <div className="mt-2 flex flex-wrap gap-1.5">
            {CSEL_EXAMPLES.map((ex) => (
              <button
                key={ex}
                type="button"
                onClick={() => {
                  setExpression(ex);
                  setPreviewError('');
                }}
                className="cursor-pointer rounded border px-1.5 py-0.5 font-mono text-[10px] transition-colors hover:bg-[var(--bg-hover)]"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--accent-text)',
                }}
              >
                {ex}
              </button>
            ))}
          </div>
        </div>

        {/* Bounded 10k Asset Previewer */}
        <div
          className="space-y-3 rounded-lg border p-3.5"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
          }}
        >
          <div>
            <div className="flex items-center gap-1.5 text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
              <Search className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
              {t('selector.previewTitle')}
            </div>
            <p className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
              {t('selector.previewSubtitle')}
            </p>
          </div>

          <div className="flex flex-col gap-2 sm:flex-row sm:items-end">
            <div className="min-w-0 flex-1">
              <AppSelect
                searchable
                label={t('selector.previewRepoLabel')}
                value={previewRepoId}
                onValueChange={setPreviewRepoId}
                placeholder={t('selector.previewRepoPlaceholder')}
                options={repositories.map((r) => ({
                  value: r.id,
                  label: r.name,
                  description: `${r.format} · ${r.type}`,
                  icon: <FormatIcon format={r.format} size="sm" />,
                }))}
              />
            </div>
            <Button
              type="button"
              variant="secondary"
              disabled={!previewRepoId || !expression.trim() || previewMut.isPending}
              onClick={() => previewMut.mutate()}
            >
              <Play className="h-3.5 w-3.5" />
              {previewMut.isPending ? t('selector.previewRunning') : t('selector.previewBtn')}
            </Button>
          </div>

          {previewError && (
            <div
              className="rounded-md border px-2.5 py-2 text-xs"
              style={{
                backgroundColor: 'var(--status-danger-bg)',
                borderColor: 'var(--status-danger-border)',
                color: 'var(--status-danger-text)',
              }}
            >
              {previewError}
            </div>
          )}

          {previewResult && (
            <div
              className="space-y-2.5 rounded-md border p-3"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <StatusBadge tone={previewResult.total > 0 ? 'success' : 'neutral'}>
                  {previewResult.totalExact
                    ? t('selector.previewMatched', { total: previewResult.total })
                    : t('selector.previewAtLeast', { total: previewResult.total })}
                </StatusBadge>
                <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {t('selector.previewScanned', { scanned: previewResult.scanned.toLocaleString() })}
                </span>
                {previewResult.truncated && (
                  <StatusBadge tone="warning" dot={false}>
                    {t('selector.previewTruncated')}
                  </StatusBadge>
                )}
              </div>

              {previewItems.length === 0 ? (
                <div className="py-2 text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('selector.previewEmpty')}
                </div>
              ) : (
                <div className="space-y-1">
                  <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    {t('selector.previewTopHint', { count: previewItems.length })}
                  </div>
                  <div
                    className="max-h-32 divide-y overflow-y-auto rounded border"
                    style={{
                      borderColor: 'var(--border-subtle)',
                      backgroundColor: 'var(--bg-code)',
                    }}
                  >
                    {previewItems.map((item) => (
                      <div
                        key={item.id}
                        className="flex items-center justify-between gap-2 px-2.5 py-1.5 font-mono text-[11px]"
                        style={{
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-code)',
                        }}
                      >
                        <span className="truncate" title={item.path}>
                          {item.path}
                        </span>
                        <CopyButton value={item.path} />
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </div>
          )}
        </div>

        {saveMut.isError && (
          <div
            className="rounded-md border px-2.5 py-2 text-xs"
            style={{
              backgroundColor: 'var(--status-danger-bg)',
              borderColor: 'var(--status-danger-border)',
              color: 'var(--status-danger-text)',
            }}
          >
            {saveMut.error.message}
          </div>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <Button type="button" variant="secondary" onClick={() => onOpenChange(false)}>
            {t('common.cancel')}
          </Button>
          <Button
            type="submit"
            variant="primary"
            disabled={!name.trim() || !expression.trim() || saveMut.isPending}
          >
            {saveMut.isPending ? t('common.saving') : isEdit ? t('common.save') : t('common.create')}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
