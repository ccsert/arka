import { useRef, useState, type ReactNode } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useI18n } from '../lib/i18n';
import { readOciTagDigest } from '../lib/ociBrowser';
import { deleteRepositoryNamedReferences, getAssetDeleteImpact } from '../client/sdk.gen';
import { ApiError, unwrap, unwrapVoid } from '../lib/api';
import { Button } from './ui/Button';
import { ConfirmDialog } from './ui/ConfirmDialog';

const batchLimit = 20;

export function OciTagBatchDelete({ repo, repoId, image, onRemoved, children }: {
  repo: string;
  repoId: string;
  image: string;
  onRemoved: (tags: string[]) => void;
  children: (state: { active: boolean; selected: string[]; locked: boolean; limit: number; toggle: (tag: string) => void }) => ReactNode;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const previewButton = useRef<HTMLButtonElement>(null);
  const modeButton = useRef<HTMLButtonElement>(null);
  const [active, setActive] = useState(false);
  const [selected, setSelected] = useState<string[]>([]);
  const [reviewed, setReviewed] = useState<string[]>([]);
  const preview = useQuery({
    queryKey: ['oci-tag-delete-preview', repo, image, reviewed], enabled: reviewed.length > 0,
    staleTime: Infinity, gcTime: 0, retry: false,
    queryFn: async ({ signal }) => {
      const rows = [];
      // Keep load bounded and return a real registry digest for each exact name.
      for (const tag of reviewed) {
        const digest = await readOciTagDigest(repo, image, tag, signal);
        const impact = unwrap(await getAssetDeleteImpact({ path: { id: repoId }, query: { subject: image, name: tag }, signal }));
        if (digest !== 'sha256:' + impact.sha256) throw new Error(t('oci.batchConflict'));
        rows.push({ tag, digest, impact });
      }
      return rows;
    },
  });
  const deletion = useMutation({
    mutationFn: async (rows: NonNullable<typeof preview.data>) => {
      unwrapVoid(await deleteRepositoryNamedReferences({
        path: { id: repoId }, body: { subject: image, items: rows.map(({ tag, digest }) => ({ name: tag, digest })) },
      }));
      return rows.map(({ tag }) => tag);
    },
    onSuccess: (removed) => {
      setSelected([]);
      setReviewed([]);
      onRemoved(removed);
      for (const key of [['oci-tags', repo, image], ['oci-manifest', repo, image], ['oci-images', repo], ['search'], ['repository', repoId]]) {
        void qc.invalidateQueries({ queryKey: key });
      }
    },
  });
  const toggle = (tag: string) => setSelected((old) => old.includes(tag) ? old.filter((v) => v !== tag) : old.length < batchLimit ? [...old, tag] : old);
  return <>
    <div className="my-2 flex flex-wrap gap-1.5">
      <Button ref={modeButton} type="button" size="sm" variant="secondary" onClick={() => {
        setActive(!active); setSelected([]); deletion.reset();
      }}>{t(active ? 'common.cancel' : 'oci.batchSelect')}</Button>
      {active && <Button ref={previewButton} type="button" size="sm" variant="danger" disabled={!selected.length || deletion.isPending}
        onClick={() => { deletion.reset(); setReviewed([...selected].sort()); }}>
        {t('oci.batchPreviewCount', { count: selected.length })}
      </Button>}
    </div>
    {active && <p className="mb-2 text-xs text-[var(--text-muted)]">{t('oci.batchLimit', { count: batchLimit })}</p>}
    {deletion.data && <p role="status" className="mb-2 text-xs">{t('oci.batchRemovedCount', { count: deletion.data.length })}</p>}
    {children({ active, selected, locked: deletion.isPending || reviewed.length > 0, limit: batchLimit, toggle })}
    <ConfirmDialog
      open={reviewed.length > 0}
      onOpenChange={(open) => { if (!open && !deletion.isPending) setReviewed([]); }}
      returnFocusTo={() => previewButton.current?.disabled ? modeButton.current : previewButton.current}
      title={t('oci.batchTitle')}
      description={t('oci.batchDescription')}
      targetName={repo + '/' + image}
      confirmText={image}
      confirmLabel={t('oci.batchDeleteCount', { count: reviewed.length })}
      loading={deletion.isPending || preview.isPending}
      confirmDisabled={!preview.isSuccess || deletion.isError}
      onConfirm={() => { if (preview.isSuccess && !deletion.isPending) deletion.mutate(preview.data); }}
      confirmCheckboxLabel={preview.isSuccess ? t('oci.batchConfirm') : undefined}
      impact={deletion.isError
        ? t(deletion.error instanceof ApiError && deletion.error.status === 409 ? 'oci.batchConflict' : 'oci.batchUnknown')
        : preview.isError ? t('oci.batchPreviewError') : undefined}
    >
      {preview.isError && <Button type="button" size="sm" variant="secondary" onClick={() => void preview.refetch()}>{t('oci.retryLoad')}</Button>}
      <ul className="max-h-56 overflow-y-auto text-xs">
        {preview.data?.map(({ tag, digest, impact }) => <li key={tag} className="border-b border-[var(--border-subtle)] py-1.5">
          <span className="block break-all font-medium">{tag}</span>
          <code className="break-all text-[var(--text-muted)]">{digest}</code>
          {impact.detailed && <p className="text-[var(--text-secondary)]">
            {t('impact.count', { count: impact.total })} · {t('impact.unselected', {
              count: Math.max(0, impact.namedReferences - preview.data.filter((r) => r.tag !== tag && r.digest === digest).length),
            })}
          </p>}
          {impact.direct && (impact.direct.complete ? <details className="mt-1">
            <summary className="cursor-pointer text-[var(--accent)]">
              {t('impact.direct', { manifests: impact.direct.manifests, layers: impact.direct.layers, blobs: impact.direct.blobs })}
            </summary>
            {impact.direct.subject && <p className="break-all">{t('impact.subject', { digest: impact.direct.subject })}</p>}
            <p className="text-[var(--text-muted)]">{t('impact.digestOrder')}</p>
            {impact.direct.digests?.map((hash, index) => <code className="block break-all" key={index}>{hash}</code>)}
          </details> : <p className="text-[var(--status-warning-text)]">{t('impact.directUnavailable')}</p>)}
          {!!impact.sharedRepositories && <p className="mt-1 break-all text-[var(--text-secondary)]">
            {t('impact.shared', { repos: impact.sharedRepositories, paths: impact.sharedPaths ?? 0 })} {impact.sharedRepositoryNames?.join(' · ')}
          </p>}
          {impact.held && <p className="text-[var(--status-warning-text)]">{t('impact.held')}</p>}
        </li>)}
      </ul>
    </ConfirmDialog>
  </>;
}
