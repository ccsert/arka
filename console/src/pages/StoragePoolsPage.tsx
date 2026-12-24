import { useId, useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  BarChart3,
  CheckCircle2,
  Cloud,
  Folder,
  Globe,
  HardDrive,
  Info,
  Key,
  KeyRound,
  Pencil,
  PlugZap,
  Plus,
  Server,
  ShieldCheck,
  Trash2,
  X,
  XCircle,
  Zap,
} from 'lucide-react';
import {
  createStoragePool,
  deleteStoragePool,
  listStoragePools,
  testStoragePool,
  updateStoragePool,
} from '../client/sdk.gen';
import type { StoragePool, StoragePoolTestResponse } from '../client/types.gen';
import { StoragePoolUsageModal } from '../components/StoragePoolUsageModal';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CredentialStatusBadge } from '../components/ui/CredentialStatusBadge';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { TextInput } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { PageHeader } from '../components/ui/PageHeader';
import { AppSelect } from '../components/ui/Select';
import { AppSwitch } from '../components/ui/Switch';
import { TableSkeleton } from '../components/ui/TableSkeleton';
import { Textarea } from '../components/ui/Textarea';
import { useToast } from '../components/ui/Toast';
import { formatBytes, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import {
  needsSwitchToAwsDefaultConfirm,
  resolvePoolAuthMode,
  validateS3PoolCredentials,
  type S3AuthMode,
} from '../lib/m1Payloads';
import {
  buildCreateStoragePoolM4Body,
  buildUpdateStoragePoolM4Body,
  needsAzureAuthModeSwitchNotice,
  resolveAzureAuthMode,
  resolveFsAccelHeader,
  resolveFsAccelHeaderChange,
  validateAzureStoragePool,
  validateFsAccelConfig,
  type AzureAuthMode,
  type FsAccelHeader,
  type StoragePoolDriverM4,
  type StoragePoolFormValuesM4,
} from '../lib/m4Payloads';
import {
  buildCreateGcsPoolBody,
  buildUpdateGcsPoolBody,
  resolveGcsAuthMode,
  validateGcsPoolForm,
  type GcsAuthMode,
} from '../lib/v11Payloads';

type StoragePoolDriverAll = StoragePoolDriverM4 | 'gcs';

export function StoragePoolsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<StoragePool | null>(null);
  const [usagePool, setUsagePool] = useState<StoragePool | null>(null);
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
      <PageHeader
        title={t('pools.title')}
        subtitle={t('pools.subtitle')}
        actions={
          pools.length > 0 ? (
            <Button variant="primary" size="sm" onClick={openCreate}>
              <Plus className="h-3.5 w-3.5" />
              {t('pools.new')}
            </Button>
          ) : undefined
        }
      />

      {deleteError && (
        <div
          className="flex items-center justify-between border-b px-4 py-2.5 text-xs md:px-6"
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
        <div className="lin-records overflow-x-auto">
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
                const isAzure = pool.driver === 'azure_blob';
                const isGcs = pool.driver === 'gcs';
                const authMode = resolvePoolAuthMode(pool.config);
                const azureAuthMode = resolveAzureAuthMode(pool.config);
                const gcsAuthMode = resolveGcsAuthMode(pool.config);
                return (
                  <tr key={pool.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                    <td className="px-6 py-3">
                      <div className="flex items-center gap-2">
                        <HardDrive className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
                        <span className="whitespace-nowrap font-medium" style={{ color: 'var(--text-primary)' }}>
                          {pool.name}
                        </span>
                        {pool.isDefault && (
                          <span
                            className="shrink-0 whitespace-nowrap rounded px-1.5 py-0.5 text-[10px] font-medium"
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
                    <td data-label={t('pools.colDriver')} className="px-4 py-3">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span
                          className="inline-flex items-center rounded border px-1.5 py-0.5 font-mono text-[11px] uppercase"
                          style={{
                            borderColor: 'var(--border-subtle)',
                            backgroundColor: 'var(--bg-subtle)',
                            color: 'var(--text-secondary)',
                          }}
                        >
                          {isS3 ? 'S3 / RustFS' : isAzure ? 'Azure Blob' : isGcs ? 'GCS' : pool.driver === 'fs' ? 'FS' : pool.driver.toUpperCase()}
                        </span>
                        {isS3 &&
                          (authMode === 'aws_default' ? (
                            <span
                              title={t('pools.authAwsDesc')}
                              className="inline-flex items-center gap-1 whitespace-nowrap rounded border px-1.5 py-0.5 text-[10px] font-medium"
                              style={{
                                backgroundColor: 'var(--status-info-bg)',
                                borderColor: 'var(--status-info-border)',
                                color: 'var(--status-info-text)',
                              }}
                            >
                              <Cloud className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
                              {t('pools.authAwsListBadge')}
                            </span>
                          ) : (
                            <CredentialStatusBadge
                              configured={Boolean(pool.config.hasAccessKey && pool.config.hasSecretKey)}
                              label={t('pools.authStaticEncrypted')}
                              unconfiguredLabel={t('pools.authStaticIncomplete')}
                              size="xs"
                            />
                          ))}
                        {isAzure &&
                          (azureAuthMode === 'default_credential' ? (
                            <span
                              title={t('pools.azureAuthDefaultDesc')}
                              className="inline-flex items-center gap-1 whitespace-nowrap rounded border px-1.5 py-0.5 text-[10px] font-medium"
                              style={{
                                backgroundColor: 'var(--status-info-bg)',
                                borderColor: 'var(--status-info-border)',
                                color: 'var(--status-info-text)',
                              }}
                            >
                              <Cloud className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
                              {t('pools.azureAuthDefaultListBadge')}
                            </span>
                          ) : azureAuthMode === 'sas' ? (
                            <CredentialStatusBadge
                              configured={Boolean(pool.config.hasSasToken)}
                              label={t('pools.azureSasConfigured')}
                              unconfiguredLabel={t('cred.unconfigured')}
                              size="xs"
                            />
                          ) : (
                            <CredentialStatusBadge
                              configured={Boolean(pool.config.hasAccountKey)}
                              label={t('pools.azureKeyConfigured')}
                              unconfiguredLabel={t('cred.unconfigured')}
                              size="xs"
                            />
                          ))}
                        {isGcs &&
                          (gcsAuthMode === 'adc' ? (
                            <span
                              title={t('pools.gcsAuthAdcDesc')}
                              className="inline-flex items-center gap-1 whitespace-nowrap rounded border px-1.5 py-0.5 text-[10px] font-medium"
                              style={{
                                backgroundColor: 'var(--status-info-bg)',
                                borderColor: 'var(--status-info-border)',
                                color: 'var(--status-info-text)',
                              }}
                            >
                              <Cloud className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
                              {t('pools.gcsAuthAdcBadge')}
                            </span>
                          ) : gcsAuthMode === 'service_account_json' ? (
                            <CredentialStatusBadge
                              configured={Boolean(pool.config.hasServiceAccountJson)}
                              label={t('pools.gcsAuthSaConfigured')}
                              unconfiguredLabel={t('cred.unconfigured')}
                              size="xs"
                            />
                          ) : (
                            <span
                              title={t('pools.gcsAuthAnonDesc')}
                              className="inline-flex items-center gap-1 whitespace-nowrap rounded border px-1.5 py-0.5 text-[10px] font-medium"
                              style={{
                                backgroundColor: 'var(--bg-subtle)',
                                borderColor: 'var(--border-subtle)',
                                color: 'var(--text-muted)',
                              }}
                            >
                              {t('pools.gcsAuthAnonBadge')}
                            </span>
                          ))}
                        {!isS3 && !isAzure && !isGcs && pool.config.fsAccelEnabled && (
                          <span
                            className="inline-flex items-center gap-1 whitespace-nowrap rounded border px-1.5 py-0.5 font-mono text-[10px] font-medium"
                            style={{
                              backgroundColor: 'var(--status-info-bg)',
                              borderColor: 'var(--status-info-border)',
                              color: 'var(--status-info-text)',
                            }}
                          >
                            <Zap className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
                            {t('pools.fsAccelListBadge', {
                              header: pool.config.fsAccelHeader ?? 'X-Accel-Redirect',
                            })}
                          </span>
                        )}
                      </div>
                      {pool.capabilities && (
                        <div className="mt-1 flex flex-wrap gap-1">
                          {pool.capabilities.uploadStaging && (
                            <span
                              className="rounded px-1.5 py-0.5 font-mono text-[10px]"
                              style={{ backgroundColor: 'var(--bg-subtle)', color: 'var(--text-muted)' }}
                            >
                              {t('pools.capStaging')}
                            </span>
                          )}
                          {pool.capabilities.generationCleanup && (
                            <span
                              className="rounded px-1.5 py-0.5 font-mono text-[10px]"
                              style={{ backgroundColor: 'var(--bg-subtle)', color: 'var(--text-muted)' }}
                            >
                              {t('pools.capGc')}
                            </span>
                          )}
                          {pool.capabilities.presignedDownload && (
                            <span
                              className="rounded px-1.5 py-0.5 font-mono text-[10px]"
                              style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                            >
                              {t('pools.capPresign')}
                            </span>
                          )}
                        </div>
                      )}
                    </td>
                    <td data-label={t('pools.colTarget')} className="min-w-36 max-w-xs px-4 py-3 text-xs [overflow-wrap:anywhere]">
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
                          </div>
                        </div>
                      ) : isAzure ? (
                        <div className="space-y-0.5">
                          <div className="font-mono" style={{ color: 'var(--text-primary)' }}>
                            {pool.config.accountName || '—'}/{pool.config.container || ''}
                          </div>
                          <div className="flex flex-wrap items-center gap-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {pool.config.prefix && <span className="font-mono">prefix: {pool.config.prefix}</span>}
                            {pool.config.endpoint && <span className="font-mono">{pool.config.endpoint}</span>}
                          </div>
                        </div>
                      ) : isGcs ? (
                        <div className="space-y-0.5">
                          <div className="font-mono" style={{ color: 'var(--text-primary)' }}>
                            gs://{pool.config.bucket || '—'}
                          </div>
                          <div className="flex flex-wrap items-center gap-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {pool.config.prefix && <span className="font-mono">prefix: {pool.config.prefix}</span>}
                            {pool.config.endpoint && <span className="font-mono">{pool.config.endpoint}</span>}
                            {pool.config.publicEndpoint && (
                              <span className="font-mono">presign: {pool.config.publicEndpoint}</span>
                            )}
                          </div>
                        </div>
                      ) : (
                        <div className="space-y-0.5">
                          <div className="font-mono" style={{ color: 'var(--text-secondary)' }}>
                            {pool.config.rootDir || '—'}
                          </div>
                          {pool.config.fsAccelEnabled && pool.config.fsAccelPrefix && (
                            <div className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              {pool.config.fsAccelHeader ?? 'X-Accel-Redirect'} → {pool.config.fsAccelPrefix}
                            </div>
                          )}
                        </div>
                      )}
                    </td>
                    <td data-label={t('pools.colRepos')} className="tabular-nums px-4 py-3 text-xs" style={{ color: 'var(--text-secondary)' }}>
                      {pool.repositoryCount}
                    </td>
                    <td data-label={t('pools.colUsage')} className="tabular-nums px-4 py-3 text-xs">
                      <div className="font-medium" style={{ color: 'var(--text-primary)' }}>
                        {formatBytes(pool.totalBytes)}
                      </div>
                      <div className="whitespace-nowrap text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        {t('pools.blobsUnit', { count: pool.blobCount.toLocaleString() })}
                      </div>
                    </td>
                    <td className="px-6 py-3 text-right">
                      <div className="inline-flex flex-wrap items-center gap-1.5">
                        <Button
                          size="sm"
                          variant="secondary"
                          onClick={() => setUsagePool(pool)}
                        >
                          <BarChart3 className="h-3 w-3" />
                          {t('pools.usageBtn')}
                        </Button>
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
                          className="cursor-pointer rounded p-1.5 text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                          title={t('pools.edit')}
                          aria-label={t('pools.edit')}
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          disabled={pool.isDefault || deleteMut.isPending}
                          onClick={() => setPendingDelete(pool)}
                          className="cursor-pointer rounded p-1.5 text-[var(--text-muted)] transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)] disabled:cursor-not-allowed disabled:opacity-35"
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

      <StoragePoolUsageModal
        pool={usagePool}
        onClose={() => setUsagePool(null)}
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
  const authModeLabelId = useId();
  const azureAuthLabelId = useId();
  const isEdit = Boolean(initial);
  const initialMode = resolvePoolAuthMode(initial?.config);
  const initialAzureMode = resolveAzureAuthMode(initial?.config);
  const initialGcsMode = resolveGcsAuthMode(initial?.config);

  const initialDriver: StoragePoolDriverAll =
    initial?.driver === 'fs'
      ? 'fs'
      : initial?.driver === 'azure_blob'
        ? 'azure_blob'
        : initial?.driver === 'gcs'
          ? 'gcs'
          : 's3';

  const [name, setName] = useState(initial?.name ?? '');
  const [driver, setDriver] = useState<StoragePoolDriverAll>(initialDriver);
  const [isDefault, setIsDefault] = useState(Boolean(initial?.isDefault));

  // FS + Reverse-Proxy Zero-Copy Offload
  const [rootDir, setRootDir] = useState(initial?.config.rootDir ?? '');
  const [fsAccelEnabled, setFsAccelEnabled] = useState(Boolean(initial?.config.fsAccelEnabled));
  const [fsAccelHeader, setFsAccelHeader] = useState<FsAccelHeader>(resolveFsAccelHeader(initial?.config));
  const [fsAccelPrefix, setFsAccelPrefix] = useState(initial?.config.fsAccelPrefix ?? '');

  // S3
  const [endpoint, setEndpoint] = useState(initial?.config.endpoint ?? '');
  const [publicEndpoint, setPublicEndpoint] = useState(initial?.config.publicEndpoint ?? '');
  const [region, setRegion] = useState(initial?.config.region ?? 'us-east-1');
  const [bucket, setBucket] = useState(initial?.config.bucket ?? '');
  const [authMode, setAuthMode] = useState<S3AuthMode>(initialMode);
  const [accessKey, setAccessKey] = useState('');
  const [secretKey, setSecretKey] = useState('');
  const [pathStyle, setPathStyle] = useState(initial ? Boolean(initial.config.pathStyle) : true);
  const [autoCreateBucket, setAutoCreateBucket] = useState(
    initial ? Boolean(initial.config.autoCreateBucket) : true,
  );

  // Azure Blob
  const [accountName, setAccountName] = useState(initial?.config.accountName ?? '');
  const [container, setContainer] = useState(initial?.config.container ?? '');
  const [azureEndpoint, setAzureEndpoint] = useState(
    initial?.driver === 'azure_blob' ? initial.config.endpoint ?? '' : '',
  );
  const [azurePrefix, setAzurePrefix] = useState(initial?.config.prefix ?? '');
  const [azureAuthMode, setAzureAuthMode] = useState<AzureAuthMode>(initialAzureMode);
  const [accountKey, setAccountKey] = useState('');
  const [sasToken, setSasToken] = useState('');

  // GCS
  const [gcsBucket, setGcsBucket] = useState(initial?.driver === 'gcs' ? initial.config.bucket ?? '' : '');
  const [gcsPrefix, setGcsPrefix] = useState(initial?.driver === 'gcs' ? initial.config.prefix ?? '' : '');
  const [gcsEndpoint, setGcsEndpoint] = useState(initial?.driver === 'gcs' ? initial.config.endpoint ?? '' : '');
  const [gcsPublicEndpoint, setGcsPublicEndpoint] = useState(
    initial?.driver === 'gcs' ? initial.config.publicEndpoint ?? '' : '',
  );
  const [gcsAuthMode, setGcsAuthMode] = useState<GcsAuthMode>(initialGcsMode);
  const [gcsServiceAccountJson, setGcsServiceAccountJson] = useState('');

  const [formError, setFormError] = useState('');
  const [confirmAwsSwitchOpen, setConfirmAwsSwitchOpen] = useState(false);

  const switchingBackToStatic = isEdit && initialMode === 'aws_default' && authMode === 'static';
  const staticKeysRequired = driver === 's3' && authMode === 'static' && (!isEdit || initialMode === 'aws_default');
  const azureModeSwitching = needsAzureAuthModeSwitchNotice(isEdit, initial, azureAuthMode);
  const azureAccountKeyRequired =
    driver === 'azure_blob' &&
    azureAuthMode === 'shared_key' &&
    (!isEdit || azureModeSwitching || !initial?.config.hasAccountKey);
  const azureSasTokenRequired =
    driver === 'azure_blob' &&
    azureAuthMode === 'sas' &&
    (!isEdit || azureModeSwitching || !initial?.config.hasSasToken);

  const currentFormValues: StoragePoolFormValuesM4 = {
    name,
    driver: driver === 'gcs' ? 's3' : driver,
    isDefault,
    rootDir,
    fsAccelEnabled,
    fsAccelHeader,
    fsAccelPrefix,
    endpoint,
    publicEndpoint,
    region,
    bucket,
    authMode,
    accessKey,
    secretKey,
    pathStyle,
    autoCreateBucket,
    accountName,
    container,
    azureEndpoint,
    azurePrefix,
    azureAuthMode,
    accountKey,
    sasToken,
  };

  const saveMut = useMutation({
    mutationFn: async () => {
      if (driver === 'gcs') {
        const gcsValues = {
          name,
          isDefault,
          bucket: gcsBucket,
          prefix: gcsPrefix,
          endpoint: gcsEndpoint,
          publicEndpoint: gcsPublicEndpoint,
          authMode: gcsAuthMode,
          serviceAccountJson: gcsServiceAccountJson,
        };
        if (isEdit && initial) {
          return unwrap(
            await updateStoragePool({
              path: { id: initial.id },
              body: buildUpdateGcsPoolBody(initial, gcsValues),
            }),
          );
        }
        return unwrap(
          await createStoragePool({
            body: buildCreateGcsPoolBody(gcsValues),
          }),
        );
      }
      if (isEdit && initial) {
        return unwrap(
          await updateStoragePool({
            path: { id: initial.id },
            body: buildUpdateStoragePoolM4Body(initial, currentFormValues),
          }),
        );
      }
      return unwrap(
        await createStoragePool({
          body: buildCreateStoragePoolM4Body(currentFormValues),
        }),
      );
    },
    onSuccess: () => {
      setAccessKey('');
      setSecretKey('');
      setAccountKey('');
      setSasToken('');
      setGcsServiceAccountJson('');
      setConfirmAwsSwitchOpen(false);
      onSaved();
    },
    onError: () => {
      setConfirmAwsSwitchOpen(false);
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setFormError('');

    if (driver === 's3') {
      const validationErr = validateS3PoolCredentials({
        isEdit,
        initialMode,
        authMode,
        accessKey,
        secretKey,
      });
      if (validationErr === 'missing_static_credentials') {
        setFormError(t('pools.staticKeysRequired'));
        return;
      }
      if (needsSwitchToAwsDefaultConfirm(isEdit, initial, authMode)) {
        setConfirmAwsSwitchOpen(true);
        return;
      }
    } else if (driver === 'fs') {
      const fsErr = validateFsAccelConfig({ fsAccelEnabled, fsAccelHeader, fsAccelPrefix });
      if (fsErr === 'missing_prefix') {
        setFormError(t('pools.fsAccelErrMissingPrefix'));
        return;
      }
      if (fsErr === 'invalid_prefix') {
        setFormError(t('pools.fsAccelErrInvalidPrefix'));
        return;
      }
    } else if (driver === 'azure_blob') {
      const azErr = validateAzureStoragePool({
        isEdit,
        initialMode: initialAzureMode,
        hasAccountKey: Boolean(initial?.config.hasAccountKey),
        hasSasToken: Boolean(initial?.config.hasSasToken),
        accountName,
        container,
        prefix: azurePrefix,
        authMode: azureAuthMode,
        accountKey,
        sasToken,
      });
      if (azErr === 'invalid_account_name') {
        setFormError(t('pools.azureErrAccountName'));
        return;
      }
      if (azErr === 'invalid_container') {
        setFormError(t('pools.azureErrContainer'));
        return;
      }
      if (azErr === 'invalid_prefix') {
        setFormError(t('pools.azureErrPrefix'));
        return;
      }
      if (azErr === 'missing_account_key') {
        setFormError(t('pools.azureErrMissingKey'));
        return;
      }
      if (azErr === 'missing_sas_token') {
        setFormError(t('pools.azureErrMissingSas'));
        return;
      }
    } else if (driver === 'gcs') {
      const gcsErr = validateGcsPoolForm({
        isEdit,
        initialMode: initialGcsMode,
        hasServiceAccountJson: Boolean(initial?.config.hasServiceAccountJson),
        bucket: gcsBucket,
        authMode: gcsAuthMode,
        serviceAccountJson: gcsServiceAccountJson,
      });
      if (gcsErr === 'invalid_bucket') {
        setFormError(t('pools.gcsErrBucket'));
        return;
      }
      if (gcsErr === 'missing_sa_json') {
        setFormError(t('pools.gcsErrMissingSa'));
        return;
      }
    }

    saveMut.mutate();
  };

  return (
    <>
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
                if (v === 's3' || v === 'fs' || v === 'azure_blob' || v === 'gcs') {
                  setDriver(v);
                  setFormError('');
                }
              }}
              options={[
                { value: 's3', label: t('pools.driverS3') },
                { value: 'azure_blob', label: t('pools.driverAzure') },
                { value: 'gcs', label: t('pools.driverGcs') },
                { value: 'fs', label: t('pools.driverFs') },
              ]}
            />
          </div>

          {driver === 'fs' ? (
            <div className="space-y-3.5">
              <TextInput
                label={t('pools.fieldRootDir')}
                value={rootDir}
                onChange={setRootDir}
                required
                placeholder="/data/blobs-archive"
                leftIcon={<Folder className="h-3.5 w-3.5" />}
              />

              {/* Local FS Reverse-Proxy Zero-Copy Offload */}
              <div
                className="space-y-3 rounded-lg border p-3.5"
                style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
              >
                <div className="flex items-center gap-1.5 text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                  <Zap className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
                  <span>{t('pools.fsAccelTitle')}</span>
                </div>

                <AppSwitch
                  checked={fsAccelEnabled}
                  onCheckedChange={(checked) => {
                    setFsAccelEnabled(checked);
                    setFormError('');
                  }}
                  label={t('pools.fsAccelEnable')}
                  description={t('pools.fsAccelEnableHint')}
                />

                {fsAccelEnabled && (
                  <div className="space-y-3 pt-1">
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <AppSelect
                        label={t('pools.fsAccelHeaderLabel')}
                        value={fsAccelHeader}
                        onValueChange={(v) => {
                          if (v === 'X-Accel-Redirect' || v === 'X-Sendfile') {
                            const next = resolveFsAccelHeaderChange(v, fsAccelPrefix);
                            setFsAccelHeader(next.fsAccelHeader);
                            setFsAccelPrefix(next.fsAccelPrefix);
                            setFormError('');
                          }
                        }}
                        options={[
                          { value: 'X-Accel-Redirect', label: 'X-Accel-Redirect (Nginx)' },
                          { value: 'X-Sendfile', label: 'X-Sendfile (Apache / Lighttpd)' },
                        ]}
                      />
                      {fsAccelHeader === 'X-Accel-Redirect' && (
                        <TextInput
                          label={t('pools.fsAccelPrefixLabel')}
                          value={fsAccelPrefix}
                          onChange={(val) => {
                            setFsAccelPrefix(val);
                            setFormError('');
                          }}
                          required
                          placeholder="/internal-blobs"
                          hint={t('pools.fsAccelPrefixHint')}
                          leftIcon={<Server className="h-3.5 w-3.5" />}
                        />
                      )}
                    </div>

                    {fsAccelHeader === 'X-Sendfile' && (
                      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        {t('pools.fsAccelSendfileHint')}
                      </div>
                    )}

                    <div
                      className="flex items-start gap-2 rounded-md border px-3 py-2 text-[11px] leading-relaxed"
                      style={{
                        backgroundColor: 'var(--status-info-bg)',
                        borderColor: 'var(--status-info-border)',
                        color: 'var(--status-info-text)',
                      }}
                    >
                      <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                      <span>{t('pools.fsAccelSecurityNote')}</span>
                    </div>
                  </div>
                )}
              </div>
            </div>
          ) : driver === 'azure_blob' ? (
            <div className="space-y-3.5">
              {/* Azure Blob 3-State Auth Mode Cards */}
              <div>
                <div
                  id={azureAuthLabelId}
                  className="mb-1.5 text-xs font-medium"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  {t('pools.azureAuthModeLabel')}
                </div>
                <div
                  role="radiogroup"
                  aria-labelledby={azureAuthLabelId}
                  className="grid grid-cols-1 gap-2 sm:grid-cols-3"
                >
                  {(
                    [
                      {
                        value: 'shared_key' as const,
                        title: t('pools.azureAuthSharedKeyTitle'),
                        desc: t('pools.azureAuthSharedKeyDesc'),
                        icon: Key,
                      },
                      {
                        value: 'sas' as const,
                        title: t('pools.azureAuthSasTitle'),
                        desc: t('pools.azureAuthSasDesc'),
                        icon: KeyRound,
                      },
                      {
                        value: 'default_credential' as const,
                        title: t('pools.azureAuthDefaultTitle'),
                        badge: t('pools.azureAuthDefaultBadge'),
                        desc: t('pools.azureAuthDefaultDesc'),
                        icon: Cloud,
                      },
                    ] as const
                  ).map((opt) => {
                    const selected = azureAuthMode === opt.value;
                    const Icon = opt.icon;
                    return (
                      <button
                        key={opt.value}
                        type="button"
                        role="radio"
                        aria-checked={selected}
                        onClick={() => {
                          setAzureAuthMode(opt.value);
                          setFormError('');
                        }}
                        className="flex cursor-pointer items-start gap-2 rounded-lg border px-2.5 py-2.5 text-left transition-colors"
                        style={{
                          borderColor: selected ? 'var(--accent)' : 'var(--border-subtle)',
                          backgroundColor: selected ? 'var(--accent-soft)' : 'var(--bg-surface)',
                        }}
                      >
                        <span
                          className="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-md border"
                          style={{
                            borderColor: selected ? 'var(--accent)' : 'var(--border-subtle)',
                            backgroundColor: 'var(--bg-surface)',
                            color: selected ? 'var(--accent-text)' : 'var(--text-muted)',
                          }}
                        >
                          <Icon className="h-3.5 w-3.5" aria-hidden="true" />
                        </span>
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1">
                            <span className="text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                              {opt.title}
                            </span>
                            {'badge' in opt && opt.badge && (
                              <span
                                className="rounded border px-1 py-0.25 font-mono text-[9px]"
                                style={{
                                  backgroundColor: 'var(--status-info-bg)',
                                  borderColor: 'var(--status-info-border)',
                                  color: 'var(--status-info-text)',
                                }}
                              >
                                {opt.badge}
                              </span>
                            )}
                          </div>
                          <p className="mt-0.5 text-[11px] leading-snug" style={{ color: 'var(--text-muted)' }}>
                            {opt.desc}
                          </p>
                        </div>
                      </button>
                    );
                  })}
                </div>
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <TextInput
                  label={t('pools.azureFieldAccountName')}
                  value={accountName}
                  onChange={(v) => {
                    setAccountName(v);
                    setFormError('');
                  }}
                  required
                  placeholder="arkaprodstore01"
                />
                <TextInput
                  label={t('pools.azureFieldContainer')}
                  value={container}
                  onChange={(v) => {
                    setContainer(v);
                    setFormError('');
                  }}
                  required
                  placeholder="arka-blobs"
                />
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <TextInput
                  label={t('pools.azureFieldEndpoint')}
                  value={azureEndpoint}
                  onChange={setAzureEndpoint}
                  placeholder="https://arkaprodstore01.blob.core.windows.net"
                  leftIcon={<Globe className="h-3.5 w-3.5" />}
                />
                <TextInput
                  label={t('pools.azureFieldPrefix')}
                  value={azurePrefix}
                  onChange={(v) => {
                    setAzurePrefix(v);
                    setFormError('');
                  }}
                  placeholder="registry/prod/"
                />
              </div>

              {azureModeSwitching && (
                <div
                  className="flex items-start gap-2 rounded-md border px-3 py-2 text-xs leading-relaxed"
                  style={{
                    backgroundColor: 'var(--status-warning-bg)',
                    borderColor: 'var(--status-warning-border)',
                    color: 'var(--status-warning-text)',
                  }}
                >
                  <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                  <span>{t('pools.azureModeSwitchHint')}</span>
                </div>
              )}

              {azureAuthMode === 'shared_key' ? (
                <TextInput
                  label={t('pools.azureFieldAccountKey')}
                  labelExtra={
                    isEdit && initialAzureMode === 'shared_key' ? (
                      <CredentialStatusBadge
                        configured={Boolean(initial?.config.hasAccountKey)}
                        label={t('pools.azureKeyConfigured')}
                        size="xs"
                      />
                    ) : undefined
                  }
                  type="password"
                  value={accountKey}
                  onChange={(val) => {
                    setAccountKey(val);
                    setFormError('');
                  }}
                  required={azureAccountKeyRequired}
                  placeholder={
                    isEdit && initialAzureMode === 'shared_key' && initial?.config.hasAccountKey
                      ? '••••••••'
                      : 'base64-shared-key'
                  }
                  hint={
                    isEdit && initialAzureMode === 'shared_key' && initial?.config.hasAccountKey
                      ? t('pools.secretKeepHint')
                      : undefined
                  }
                  leftIcon={<Key className="h-3.5 w-3.5" />}
                />
              ) : azureAuthMode === 'sas' ? (
                <TextInput
                  label={t('pools.azureFieldSasToken')}
                  labelExtra={
                    isEdit && initialAzureMode === 'sas' ? (
                      <CredentialStatusBadge
                        configured={Boolean(initial?.config.hasSasToken)}
                        label={t('pools.azureSasConfigured')}
                        size="xs"
                      />
                    ) : undefined
                  }
                  type="password"
                  value={sasToken}
                  onChange={(val) => {
                    setSasToken(val);
                    setFormError('');
                  }}
                  required={azureSasTokenRequired}
                  placeholder={
                    isEdit && initialAzureMode === 'sas' && initial?.config.hasSasToken
                      ? '••••••••'
                      : 'sv=2024-01-01&ss=b&srt=co&sp=rwdlac&sig=...'
                  }
                  hint={
                    isEdit && initialAzureMode === 'sas' && initial?.config.hasSasToken
                      ? t('pools.secretKeepHint')
                      : undefined
                  }
                  leftIcon={<KeyRound className="h-3.5 w-3.5" />}
                />
              ) : (
                <div
                  className="flex items-start gap-2.5 rounded-lg border px-3.5 py-3 text-xs"
                  style={{
                    backgroundColor: 'var(--status-info-bg)',
                    borderColor: 'var(--status-info-border)',
                    color: 'var(--status-info-text)',
                  }}
                >
                  <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
                  <div className="space-y-0.5">
                    <div className="font-semibold">{t('pools.azureAuthDefaultNoticeTitle')}</div>
                    <p className="text-[11px] leading-relaxed opacity-90">
                      {t('pools.azureAuthDefaultNoticeBody')}
                    </p>
                  </div>
                </div>
              )}
            </div>
          ) : driver === 'gcs' ? (
            <div className="space-y-3.5">
              <AppSelect
                label={t('pools.gcsAuthLabel')}
                value={gcsAuthMode}
                onValueChange={(v) => {
                  if (v === 'adc' || v === 'service_account_json' || v === 'anonymous') {
                    setGcsAuthMode(v);
                    setFormError('');
                  }
                }}
                options={[
                  {
                    value: 'adc',
                    label: t('pools.gcsAuthAdc'),
                    description: t('pools.gcsAuthAdcDesc'),
                  },
                  {
                    value: 'service_account_json',
                    label: t('pools.gcsAuthSa'),
                    description: t('pools.gcsAuthSaDesc'),
                  },
                  {
                    value: 'anonymous',
                    label: t('pools.gcsAuthAnon'),
                    description: t('pools.gcsAuthAnonDesc'),
                  },
                ]}
              />

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <TextInput
                  label={t('pools.gcsFieldBucket')}
                  value={gcsBucket}
                  onChange={(val) => {
                    setGcsBucket(val);
                    setFormError('');
                  }}
                  required
                  placeholder="arka-artifacts-prod"
                />
                <TextInput
                  label={t('pools.gcsFieldPrefix')}
                  value={gcsPrefix}
                  onChange={setGcsPrefix}
                  placeholder="production"
                />
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <TextInput
                  label={t('pools.gcsFieldEndpoint')}
                  type="url"
                  value={gcsEndpoint}
                  onChange={setGcsEndpoint}
                  placeholder={gcsAuthMode === 'anonymous' ? 'http://127.0.0.1:4443' : 'https://storage.googleapis.com'}
                  leftIcon={<Globe className="h-3.5 w-3.5" />}
                />
                <TextInput
                  label={t('pools.gcsFieldPublicEndpoint')}
                  type="url"
                  value={gcsPublicEndpoint}
                  onChange={setGcsPublicEndpoint}
                  placeholder="https://storage.googleapis.com"
                  leftIcon={<Globe className="h-3.5 w-3.5" />}
                />
              </div>

              {gcsAuthMode === 'service_account_json' && (
                <Textarea
                  label={t('pools.gcsFieldSaJson')}
                  value={gcsServiceAccountJson}
                  onChange={(val) => {
                    setGcsServiceAccountJson(val);
                    setFormError('');
                  }}
                  required={!isEdit || initialGcsMode !== 'service_account_json' || !initial?.config.hasServiceAccountJson}
                  mono
                  rows={5}
                  placeholder='{"type":"service_account","client_email":"...","private_key":"..."}'
                  hint={
                    isEdit && initialGcsMode === 'service_account_json' && initial?.config.hasServiceAccountJson
                      ? t('pools.gcsFieldSaJsonHint')
                      : undefined
                  }
                />
              )}
            </div>
          ) : (
            <div className="space-y-3.5">
              {/* S3 Auth Mode Segmented Cards */}
              <div>
                <div
                  id={authModeLabelId}
                  className="mb-1.5 text-xs font-medium"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  {t('pools.authModeLabel')}
                </div>
                <div
                  role="radiogroup"
                  aria-labelledby={authModeLabelId}
                  className="grid grid-cols-1 gap-2 sm:grid-cols-2"
                >
                  {(
                    [
                      {
                        value: 'static' as const,
                        title: t('pools.authStaticTitle'),
                        desc: t('pools.authStaticDesc'),
                        icon: Key,
                      },
                      {
                        value: 'aws_default' as const,
                        title: t('pools.authAwsTitle'),
                        badge: t('pools.authAwsBadge'),
                        desc: t('pools.authAwsDesc'),
                        icon: Cloud,
                      },
                    ] as const
                  ).map((opt) => {
                    const selected = authMode === opt.value;
                    const Icon = opt.icon;
                    return (
                      <button
                        key={opt.value}
                        type="button"
                        role="radio"
                        aria-checked={selected}
                        onClick={() => {
                          setAuthMode(opt.value);
                          setFormError('');
                        }}
                        className="flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors"
                        style={{
                          borderColor: selected ? 'var(--accent)' : 'var(--border-subtle)',
                          backgroundColor: selected ? 'var(--accent-soft)' : 'var(--bg-surface)',
                        }}
                      >
                        <span
                          className="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-md border"
                          style={{
                            borderColor: selected ? 'var(--accent)' : 'var(--border-subtle)',
                            backgroundColor: 'var(--bg-surface)',
                            color: selected ? 'var(--accent-text)' : 'var(--text-muted)',
                          }}
                        >
                          <Icon className="h-3.5 w-3.5" aria-hidden="true" />
                        </span>
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span
                              className="text-xs font-semibold"
                              style={{ color: 'var(--text-primary)' }}
                            >
                              {opt.title}
                            </span>
                            {'badge' in opt && opt.badge && (
                              <span
                                className="rounded border px-1 py-0.25 font-mono text-[10px]"
                                style={{
                                  backgroundColor: 'var(--status-info-bg)',
                                  borderColor: 'var(--status-info-border)',
                                  color: 'var(--status-info-text)',
                                }}
                              >
                                {opt.badge}
                              </span>
                            )}
                          </div>
                          <p
                            className="mt-0.5 text-[11px] leading-relaxed"
                            style={{ color: 'var(--text-muted)' }}
                          >
                            {opt.desc}
                          </p>
                        </div>
                      </button>
                    );
                  })}
                </div>
              </div>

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

              {authMode === 'static' ? (
                <div className="space-y-2.5">
                  {switchingBackToStatic && (
                    <div
                      className="flex items-start gap-2 rounded-md border px-3 py-2 text-xs leading-relaxed"
                      style={{
                        backgroundColor: 'var(--status-info-bg)',
                        borderColor: 'var(--status-info-border)',
                        color: 'var(--status-info-text)',
                      }}
                    >
                      <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                      <span>{t('pools.switchToStaticHint')}</span>
                    </div>
                  )}
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <TextInput
                      label={t('pools.fieldAccessKey')}
                      labelExtra={
                        isEdit && initialMode === 'static' ? (
                          <CredentialStatusBadge
                            configured={Boolean(initial?.config.hasAccessKey)}
                            size="xs"
                          />
                        ) : undefined
                      }
                      value={accessKey}
                      onChange={(val) => {
                        setAccessKey(val);
                        setFormError('');
                      }}
                      required={staticKeysRequired}
                      placeholder={
                        isEdit && initialMode === 'static' && initial?.config.hasAccessKey
                          ? '••••••••'
                          : 'arka-rustfs'
                      }
                      hint={isEdit && initialMode === 'static' ? t('pools.secretKeepHint') : undefined}
                      leftIcon={<Key className="h-3.5 w-3.5" />}
                    />
                    <TextInput
                      label={t('pools.fieldSecretKey')}
                      labelExtra={
                        isEdit && initialMode === 'static' ? (
                          <CredentialStatusBadge
                            configured={Boolean(initial?.config.hasSecretKey)}
                            size="xs"
                          />
                        ) : undefined
                      }
                      type="password"
                      value={secretKey}
                      onChange={(val) => {
                        setSecretKey(val);
                        setFormError('');
                      }}
                      required={staticKeysRequired}
                      placeholder={
                        isEdit && initialMode === 'static' && initial?.config.hasSecretKey
                          ? '••••••••'
                          : 'secret'
                      }
                      hint={isEdit && initialMode === 'static' ? t('pools.secretKeepHint') : undefined}
                      leftIcon={<Key className="h-3.5 w-3.5" />}
                    />
                  </div>
                </div>
              ) : (
                <div
                  className="flex items-start gap-2.5 rounded-lg border px-3.5 py-3 text-xs"
                  style={{
                    backgroundColor: 'var(--status-info-bg)',
                    borderColor: 'var(--status-info-border)',
                    color: 'var(--status-info-text)',
                  }}
                >
                  <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
                  <div className="space-y-0.5">
                    <div className="font-semibold">{t('pools.authAwsNoticeTitle')}</div>
                    <p className="text-[11px] leading-relaxed opacity-90">
                      {t('pools.authAwsNoticeBody')}
                    </p>
                  </div>
                </div>
              )}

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

          {(formError || saveMut.isError) && (
            <div
              className="rounded-md border px-2.5 py-2 text-xs"
              style={{
                backgroundColor: 'var(--status-danger-bg)',
                borderColor: 'var(--status-danger-border)',
                color: 'var(--status-danger-text)',
              }}
            >
              {formError || saveMut.error?.message}
            </div>
          )}

          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="secondary" onClick={() => onOpenChange(false)}>
              {t('common.cancel')}
            </Button>
            <Button
              type="submit"
              variant="primary"
              disabled={
                saveMut.isPending ||
                (staticKeysRequired && (!accessKey.trim() || !secretKey)) ||
                (azureAccountKeyRequired && !accountKey.trim()) ||
                (azureSasTokenRequired && !sasToken.trim())
              }
            >
              {saveMut.isPending ? t('common.saving') : isEdit ? t('common.save') : t('common.create')}
            </Button>
          </div>
        </form>
      </Modal>

      <ConfirmDialog
        open={confirmAwsSwitchOpen}
        onOpenChange={setConfirmAwsSwitchOpen}
        title={t('confirm.poolSwitchAwsTitle')}
        description={t('confirm.poolSwitchAwsDesc')}
        impact={t('confirm.poolSwitchAwsImpact')}
        targetName={initial?.name}
        confirmLabel={t('confirm.poolSwitchAwsBtn')}
        variant="warning"
        loading={saveMut.isPending}
        onConfirm={() => saveMut.mutate()}
      />
    </>
  );
}
