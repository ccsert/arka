import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Plus, Tag, Trash2 } from 'lucide-react';
import {
  deleteAssetProperty,
  getAssetProperties,
  setAssetProperties,
} from '../client/sdk.gen';
import { Button } from './ui/Button';
import { TextInput } from './ui/Input';
import { useToast } from './ui/Toast';
import { unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { isValidPropertyKey } from '../lib/v11Payloads';

export function AssetPropertiesSection({
  repoId,
  assetId,
  canEdit,
}: {
  repoId: string;
  assetId: string;
  canEdit: boolean;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [keyInput, setKeyInput] = useState('');
  const [valInput, setValInput] = useState('');
  const [validationError, setValidationError] = useState('');

  const queryKey = ['asset-properties', repoId, assetId] as const;

  const propsQuery = useQuery({
    queryKey,
    enabled: Boolean(repoId && assetId),
    queryFn: async () =>
      unwrap(
        await getAssetProperties({
          path: { id: repoId, assetId },
        }),
      ),
  });

  const upsertMut = useMutation({
    mutationFn: async (entry: { key: string; value: string }) =>
      unwrap(
        await setAssetProperties({
          path: { id: repoId, assetId },
          body: {
            mode: 'merge',
            properties: [entry],
          },
        }),
      ),
    onSuccess: () => {
      setKeyInput('');
      setValInput('');
      setValidationError('');
      toast.success(t('props.saved'));
      void qc.invalidateQueries({ queryKey });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteMut = useMutation({
    mutationFn: async (key: string) =>
      unwrapVoid(
        await deleteAssetProperty({
          path: { id: repoId, assetId, key },
        }),
      ),
    onSuccess: () => {
      toast.success(t('props.deleted'));
      void qc.invalidateQueries({ queryKey });
    },
    onError: (err) => toast.apiError(err),
  });

  const items = propsQuery.data?.items ?? [];

  const handleAdd = (e: FormEvent) => {
    e.preventDefault();
    const k = keyInput.trim();
    if (!isValidPropertyKey(k)) {
      setValidationError(t('props.invalidKey'));
      return;
    }
    setValidationError('');
    upsertMut.mutate({ key: k, value: valInput });
  };

  return (
    <section
      className="border-b px-4 py-4 md:px-6"
      style={{ borderColor: 'var(--border-subtle)' }}
    >
      <div className="mb-3 flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <Tag className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
          <h3
            className="text-[11px] font-semibold uppercase tracking-wider"
            style={{ color: 'var(--text-muted)' }}
          >
            {t('props.title')}
          </h3>
          {items.length > 0 && (
            <span
              className="rounded px-1.5 py-0.5 font-mono text-[10px] tabular-nums"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                color: 'var(--text-muted)',
              }}
            >
              {items.length}
            </span>
          )}
        </div>
      </div>

      {propsQuery.isLoading ? (
        <div className="text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('common.loading')}
        </div>
      ) : items.length === 0 ? (
        <div className="text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('props.empty')}
        </div>
      ) : (
        <div className="flex flex-wrap gap-1.5">
          {items.map((prop, idx) => (
            <div
              key={prop.key || String(idx)}
              className="inline-flex max-w-full items-center gap-1.5 rounded-md border px-2 py-1 text-xs"
              style={{
                borderColor: 'var(--border-subtle)',
                backgroundColor: 'var(--bg-subtle)',
              }}
            >
              <span
                className="font-mono text-[11px] font-medium"
                style={{ color: 'var(--accent-text)' }}
              >
                {prop.key}
              </span>
              <span style={{ color: 'var(--text-muted)' }}>=</span>
              <span
                className="truncate font-mono text-[11px]"
                style={{ color: 'var(--text-primary)' }}
                title={prop.value}
              >
                {prop.value}
              </span>
              {canEdit && (
                <button
                  type="button"
                  onClick={() => deleteMut.mutate(prop.key)}
                  disabled={deleteMut.isPending}
                  aria-label={`${t('common.delete')} ${prop.key}`}
                  title={t('common.delete')}
                  className="ml-0.5 cursor-pointer rounded p-0.5 transition-colors hover:bg-[var(--bg-hover)]"
                  style={{ color: 'var(--text-muted)' }}
                >
                  <Trash2 className="h-3 w-3" />
                </button>
              )}
            </div>
          ))}
        </div>
      )}

      {canEdit && (
        <form onSubmit={handleAdd} className="mt-3 space-y-2">
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-12">
            <div className="sm:col-span-5">
              <TextInput
                value={keyInput}
                onChange={(v) => {
                  setKeyInput(v);
                  if (validationError) setValidationError('');
                }}
                placeholder={t('props.keyPlaceholder')}
              />
            </div>
            <div className="sm:col-span-5">
              <TextInput
                value={valInput}
                onChange={setValInput}
                placeholder={t('props.valuePlaceholder')}
              />
            </div>
            <div className="sm:col-span-2">
              <Button
                type="submit"
                size="sm"
                variant="secondary"
                disabled={upsertMut.isPending || !keyInput.trim()}
                className="h-8 w-full justify-center"
              >
                <Plus className="h-3.5 w-3.5" />
                {upsertMut.isPending ? t('props.saving') : t('props.addBtn')}
              </Button>
            </div>
          </div>
          {validationError && (
            <p className="text-[11px]" style={{ color: 'var(--status-danger-text)' }}>
              {validationError}
            </p>
          )}
        </form>
      )}
    </section>
  );
}
