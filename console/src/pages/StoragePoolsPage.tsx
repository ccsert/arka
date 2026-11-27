import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  CheckCircle2,
  Folder,
  Globe,
  HardDrive,
  Key,
  Pencil,
  PlugZap,
  Plus,
  Trash2,
  X,
  XCircle,
} from 'lucide-react';
import {
  createStoragePool,
  deleteStoragePool,
  listStoragePools,
  testStoragePool,
  updateStoragePool,
} from '../client/sdk.gen';
import type { StoragePool, StoragePoolTestResponse } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { TextInput } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { AppSelect } from '../components/ui/Select';
import { AppSwitch } from '../components/ui/Switch';
import { TableSkeleton } from '../components/ui/TableSkeleton';
import { useToast } from '../components/ui/Toast';
import { formatBytes, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function StoragePoolsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<StoragePool | null>(null);
  const [pendingDelete, setPendingDelete] = useState<StoragePool | null>(null);
  const [testResults, setTestResults] = useState<Record<string, StoragePoolTestResponse>>({});
  const [testingId, setTestingId] = useState('');
  const [deleteError, setDeleteError] = useState('');

  const poolsQuery = useQuery({
    queryKey: ['storage-pools'],
    queryFn: async () => unwrap(await listStoragePools()),
  });

  const testMut = useMutation({
    mutationFn: async (id: string) => {
      setTestingId(id);
      return { id, res: unwrap(await testStoragePool({ path: { id } })) };
    },
    onSuccess: ({ id, res }) => {
      setTestResults((prev) => ({ ...prev, [id]: res }));
      if (res.ok) {
        toast.success(t('pools.testOk', { ms: res.latencyMs }));
      } else {
        toast.error(t('pools.testFail', { msg: res.message }));
      }
      setTestingId('');
    },
    onError: (err, id) => {
      setTestResults((prev) => ({
        ...prev,
        [id]: { ok: false, driver: '', latencyMs: 0, message: err.message },
      }));
      toast.apiError(err);
      setTestingId('');
    },
  });

  const deleteMut = useMutation({
    mutationFn: async (id: string) => {
      setDeleteError('');
      await unwrapVoid(await deleteStoragePool({ path: { id } }));
    },
    onSuccess: () => {
      setPendingDelete(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['storage-pools'] });
    },
    onError: (err) => {
      setPendingDelete(null);
      setDeleteError(err.message);
      toast.apiError(err);
    },
  });

  const pools = poolsQuery.data?.items ?? [];

  const openCreate = () => {
    setEditing(null);
    setDialogOpen(true);
  };

  const openEdit = (pool: StoragePool) => {
    setEditing(pool);
    setDialogOpen(true);
  };

  return (
    <div>
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1
            className="text-[19px] font-semibold tracking-[-0.02em]"
            style={{ color: 'var(--text-primary)' }}
          >
            {t('pools.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('pools.subtitle')}
          </p>
        </div>

        <Button variant="primary" size="sm" onClick={openCreate}>
          <Plus className="h-3.5 w-3.5" />
          {t('pools.new')}
        </Button>
      </div>

      {deleteError && (
        <div
          className="flex items-center justify-between border-b px-6 py-2.5 text-xs"
          style={{
            backgroundColor: 'var(--status-danger-bg)',
            borderColor: 'var(--status-danger-border)',
            color: 'var(--status-danger-text)',
          }}
        >
          <span>{deleteError}</span>
          <button
            type="button"
            onClick={() => setDeleteError('')}
            aria-label={t('common.close')}
            title={t('common.close')}
            className="cursor-pointer p-0.5"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      {poolsQuery.isError ? (
        <ErrorState error={poolsQuery.error} onRetry={() => void poolsQuery.refetch()} />
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-[13px]">
            <thead
              className="border-b text-[11px] font-medium uppercase tracking-wider"
              style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
            >
              <tr>
                <th className="whitespace-nowrap px-6 py-2.5">{t('pools.colName')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('pools.colDriver')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('pools.colTarget')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('pools.colRepos')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('pools.colUsage')}</th>
                <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {poolsQuery.isLoading ? (
                <TableSkeleton rows={4} columns={6} />
              ) : pools.length === 0 ? (
                <tr>
                  <td colSpan={6}>
                    <EmptyState
                      icon={<HardDrive className="h-4 w-4" />}
                      title={t('pools.empty')}
                      action={
                        <Button size="sm" variant="primary" onClick={openCreate}>
                          <Plus className="h-3.5 w-3.5" />
                          {t('pools.new')}
                        </Button>
                      }
                    />
                  </td>
                </tr>
              ) : (
              pools.map((pool) => {
                const probe = testResults[pool.id];
                const isS3 = pool.driver === 's3';
                return (
                  <tr key={pool.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                    <td className="px-6 py-3">
                      <div className="flex items-center gap-2">
                        <HardDrive className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
                        <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                          {pool.name}
                        </span>
                        {pool.isDefault && (
                          <span
                            className="rounded px-1.5 py-0.5 text-[10px] font-medium"
                            style={{
                              backgroundColor: 'var(--accent-soft)',
                              color: 'var(--accent-text)',
                            }}
                          >
                            {t('pools.defaultBadge')}
                          </span>
                        )}
                      </div>
                      {probe && (
                        <div className="mt-1 flex items-center gap-1 text-[11px]">
                          {probe.ok ? (
                            <span
                              className="inline-flex items-center gap-1"
                              style={{ color: 'var(--status-success-text)' }}
                            >
                              <CheckCircle2 className="h-3 w-3" />
                              {t('pools.testOk', { ms: probe.latencyMs })}
                            </span>
                          ) : (
                            <span
                              className="inline-flex items-center gap-1"
                              style={{ color: 'var(--status-danger-text)' }}
                            >
                              <XCircle className="h-3 w-3" />
                              {t('pools.testFail', { msg: probe.message })}
                            </span>
                          )}
                        </div>
                      )}
                    </td>
                    <td className="px-4 py-3">
                      <span
                        className="inline-flex items-center rounded border px-1.5 py-0.5 font-mono text-[11px] uppercase"
                        style={{
                          borderColor: 'var(--border-subtle)',
                          backgroundColor: 'var(--bg-subtle)',
                          color: 'var(--text-secondary)',
                        }}
                      >
                        {isS3 ? 'S3 / RustFS' : 'FS'}
                      </span>
                    </td>
                    <td className="px-4 py-3 text-xs">
                      {isS3 ? (
                        <div className="space-y-0.5">
                          <div className="font-mono" style={{ color: 'var(--text-primary)' }}>
                            {pool.config.endpoint || '—'}/{pool.config.bucket || ''}
                          </div>
                          <div className="flex flex-wrap items-center gap-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {pool.config.region && <span>{pool.config.region}</span>}
                            {pool.config.publicEndpoint && (
                              <span className="font-mono">presign: {pool.config.publicEndpoint}</span>
                            )}
                            {pool.config.hasAccessKey && pool.config.hasSecretKey && (
                              <span className="inline-flex items-center gap-1">
                                <Key className="h-2.5 w-2.5" />
                                {t('pools.credentialsConfigured')}
                              </span>
                            )}
                          </div>
                        </div>
                      ) : (
                        <span className="font-mono" style={{ color: 'var(--text-secondary)' }}>
                          {pool.config.rootDir || '—'}
                        </span>
                      )}
                    </td>
                    <td className="tabular-nums px-4 py-3 text-xs" style={{ color: 'var(--text-secondary)' }}>
                      {pool.repositoryCount}
                    </td>
                    <td className="tabular-nums px-4 py-3 text-xs">
                      <div className="font-medium" style={{ color: 'var(--text-primary)' }}>
                        {formatBytes(pool.totalBytes)}
                      </div>
                      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        {t('pools.blobsUnit', { count: pool.blobCount })}
                      </div>
                    </td>
                    <td className="px-6 py-3 text-right">
                      <div className="inline-flex items-center gap-1.5">
                        <Button
                          size="sm"
                          variant="secondary"
                          disabled={testingId === pool.id}
                          onClick={() => testMut.mutate(pool.id)}
                        >
                          <PlugZap className="h-3 w-3" />
                          {testingId === pool.id ? t('pools.testing') : t('pools.testBtn')}
                        </Button>
                        <button
                          type="button"
                          onClick={() => openEdit(pool)}
                          className="cursor-pointer rounded p-1.5 transition-colors hover:bg-[var(--bg-hover)]"
                          style={{ color: 'var(--text-muted)' }}
                          title={t('pools.edit')}
                          aria-label={t('pools.edit')}
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          disabled={pool.isDefault || deleteMut.isPending}
                          onClick={() => setPendingDelete(pool)}
                          className="cursor-pointer rounded p-1.5 transition-colors hover:bg-[var(--status-danger-bg)] disabled:cursor-not-allowed disabled:opacity-35"
                          style={{ color: 'var(--text-muted)' }}
                          title={t('common.delete')}
                          aria-label={t('common.delete')}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>
      )}

      <StoragePoolDialog
        key={editing?.id ?? 'create'}
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        initial={editing}
        onSaved={() => {
          setDialogOpen(false);
          toast.success(editing ? t('toast.saved') : t('toast.created'));
          void qc.invalidateQueries({ queryKey: ['storage-pools'] });
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingDelete)}
        onOpenChange={(open) => {
          if (!open) setPendingDelete(null);
        }}
        title={t('confirm.deletePoolTitle')}
        description={t('confirm.deletePoolDesc')}
        targetName={pendingDelete?.name}
        confirmLabel={t('common.delete')}
        loading={deleteMut.isPending}
        onConfirm={() => {
          if (pendingDelete) deleteMut.mutate(pendingDelete.id);
        }}
      />
    </div>
  );
}

function StoragePoolDialog({
  open,
  onOpenChange,
  initial,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  initial: StoragePool | null;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const isEdit = Boolean(initial);

  const [name, setName] = useState(initial?.name ?? '');
  const [driver, setDriver] = useState<'s3' | 'fs'>(initial?.driver === 'fs' ? 'fs' : 's3');
  const [isDefault, setIsDefault] = useState(Boolean(initial?.isDefault));
  const [rootDir, setRootDir] = useState(initial?.config.rootDir ?? '');
  const [endpoint, setEndpoint] = useState(initial?.config.endpoint ?? '');
  const [publicEndpoint, setPublicEndpoint] = useState(initial?.config.publicEndpoint ?? '');
  const [region, setRegion] = useState(initial?.config.region ?? 'us-east-1');
  const [bucket, setBucket] = useState(initial?.config.bucket ?? '');
  const [accessKey, setAccessKey] = useState('');
  const [secretKey, setSecretKey] = useState('');
  const [pathStyle, setPathStyle] = useState(initial ? Boolean(initial.config.pathStyle) : true);
  const [autoCreateBucket, setAutoCreateBucket] = useState(
    initial ? Boolean(initial.config.autoCreateBucket) : true,
  );

  const saveMut = useMutation({
    mutationFn: async () => {
      if (isEdit && initial) {
        return unwrap(
          await updateStoragePool({
            path: { id: initial.id },
            body:
              driver === 'fs'
                ? { name, isDefault, rootDir }
                : {
                    name,
                    isDefault,
                    endpoint,
                    publicEndpoint,
                    region,
                    bucket,
                    pathStyle,
                    autoCreateBucket,
                    ...(accessKey ? { accessKey } : {}),
                    ...(secretKey ? { secretKey } : {}),
                  },
          }),
        );
      }
      return unwrap(
        await createStoragePool({
          body:
            driver === 'fs'
              ? { name, driver: 'fs', isDefault, rootDir }
              : {
                  name,
                  driver: 's3',
                  isDefault,
                  endpoint,
                  publicEndpoint: publicEndpoint || undefined,
                  region,
                  bucket,
                  accessKey,
                  secretKey,
                  pathStyle,
                  autoCreateBucket,
                },
        }),
      );
    },
    onSuccess: onSaved,
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    saveMut.mutate();
  };

  return (
    <Modal open={open} onOpenChange={onOpenChange} title={isEdit ? t('pools.edit') : t('pools.new')} size="lg">
      <form onSubmit={handleSubmit} className="space-y-3.5">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <TextInput
              label={t('pools.fieldName')}
              value={name}
              onChange={setName}
              required
              placeholder="rustfs-hot"
            />
            <AppSelect
              label={t('pools.fieldDriver')}
              value={driver}
              disabled={isEdit}
              onValueChange={(v) => {
                if (v === 's3' || v === 'fs') setDriver(v);
              }}
              options={[
                { value: 's3', label: t('pools.driverS3') },
                { value: 'fs', label: t('pools.driverFs') },
              ]}
            />
          </div>

          {driver === 'fs' ? (
            <TextInput
              label={t('pools.fieldRootDir')}
              value={rootDir}
              onChange={setRootDir}
              required
              placeholder="/data/blobs-archive"
              leftIcon={<Folder className="h-3.5 w-3.5" />}
            />
          ) : (
            <div className="space-y-3">
              <TextInput
                label={t('pools.fieldEndpoint')}
                type="url"
                value={endpoint}
                onChange={setEndpoint}
                required
                placeholder="http://rustfs:9000"
                leftIcon={<Globe className="h-3.5 w-3.5" />}
              />
              <TextInput
                label={t('pools.fieldPublicEndpoint')}
                type="url"
                value={publicEndpoint}
                onChange={setPublicEndpoint}
                placeholder="https://blobs.example.com"
                leftIcon={<Globe className="h-3.5 w-3.5" />}
              />
              <div className="grid grid-cols-2 gap-3">
                <TextInput
                  label={t('pools.fieldBucket')}
                  value={bucket}
                  onChange={setBucket}
                  required
                  placeholder="arka-blobs-prod"
                />
                <TextInput
                  label={t('pools.fieldRegion')}
                  value={region}
                  onChange={setRegion}
                  placeholder="us-east-1"
                />
              </div>
              <div className="grid grid-cols-2 gap-3">
                <TextInput
                  label={t('pools.fieldAccessKey')}
                  value={accessKey}
                  onChange={setAccessKey}
                  required={!isEdit}
                  placeholder={isEdit && initial?.config.hasAccessKey ? '••••••••' : 'arka-rustfs'}
                  hint={isEdit ? t('pools.secretKeepHint') : undefined}
                  leftIcon={<Key className="h-3.5 w-3.5" />}
                />
                <TextInput
                  label={t('pools.fieldSecretKey')}
                  type="password"
                  value={secretKey}
                  onChange={setSecretKey}
                  required={!isEdit}
                  placeholder={isEdit && initial?.config.hasSecretKey ? '••••••••' : 'secret'}
                  hint={isEdit ? t('pools.secretKeepHint') : undefined}
                  leftIcon={<Key className="h-3.5 w-3.5" />}
                />
              </div>
              <div className="space-y-2.5 pt-1">
                <AppSwitch
                  checked={pathStyle}
                  onCheckedChange={setPathStyle}
                  label={t('pools.fieldPathStyle')}
                  description={t('pools.fieldPathStyleHint')}
                />
                <AppSwitch
                  checked={autoCreateBucket}
                  onCheckedChange={setAutoCreateBucket}
                  label={t('pools.fieldAutoBucket')}
                />
              </div>
            </div>
          )}

          <div className="border-t pt-3" style={{ borderColor: 'var(--border-subtle)' }}>
            <AppSwitch
              checked={isDefault}
              onCheckedChange={setIsDefault}
              label={t('pools.fieldDefault')}
              description={t('pools.fieldDefaultHint')}
            />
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

          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="secondary" onClick={() => onOpenChange(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={saveMut.isPending}>
              {saveMut.isPending ? t('common.saving') : isEdit ? t('common.save') : t('common.create')}
            </Button>
          </div>
        </form>
      </Modal>
  );
}
