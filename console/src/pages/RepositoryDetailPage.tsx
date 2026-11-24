import { useEffect, useState, type FormEvent } from 'react';
import { Link, useParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ArrowLeft,
  ArrowUpRight,
  Check,
  Copy,
  Download,
  Trash2,
  Upload,
} from 'lucide-react';
import {
  deleteRepositoryAsset,
  getRepository,
  getRepositoryRetention,
  getRepositorySnippets,
  listRepositoryArtifacts,
  listRepositoryAssets,
  promoteRepository,
  runRepositoryRetention,
  updateRepository,
  upsertRepositoryRetention,
} from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { FileDropzone } from '../components/ui/FileDropzone';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSwitch } from '../components/ui/Switch';
import { formatBytes, formatDate, getStoredToken, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';

export function RepositoryDetailPage({ publicMode = false }: { publicMode?: boolean }) {
  const { id = '' } = useParams();
  const { t } = useI18n();
  const { principal } = useAuth();
  const qc = useQueryClient();

  const canAdmin = !publicMode && principal?.authenticated && principal.role === 'admin';

  const [uploadPath, setUploadPath] = useState('');
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [copiedTitle, setCopiedTitle] = useState('');

  const [maxAgeDays, setMaxAgeDays] = useState(30);
  const [keepLastVersions, setKeepLastVersions] = useState(5);
  const [pathPrefix, setPathPrefix] = useState('');
  const [retentionEnabled, setRetentionEnabled] = useState(true);

  const repoQuery = useQuery({
    queryKey: ['repository', id],
    enabled: Boolean(id),
    queryFn: async () => unwrap(await getRepository({ path: { id } })),
  });

  const assetsQuery = useQuery({
    queryKey: ['repository', id, 'assets'],
    enabled: Boolean(id),
    queryFn: async () => unwrap(await listRepositoryAssets({ path: { id } })),
  });

  const artifactsQuery = useQuery({
    queryKey: ['repository', id, 'artifacts'],
    enabled: Boolean(id),
    queryFn: async () => unwrap(await listRepositoryArtifacts({ path: { id } })),
  });

  const snippetsQuery = useQuery({
    queryKey: ['repository', id, 'snippets'],
    enabled: Boolean(id),
    queryFn: async () => unwrap(await getRepositorySnippets({ path: { id } })),
  });

  const retentionQuery = useQuery({
    queryKey: ['repository', id, 'retention'],
    enabled: Boolean(id) && Boolean(canAdmin),
    retry: false,
    queryFn: async () => unwrap(await getRepositoryRetention({ path: { id } })),
  });

  useEffect(() => {
    if (retentionQuery.data) {
      setMaxAgeDays(retentionQuery.data.maxAgeDays);
      setKeepLastVersions(retentionQuery.data.keepLastVersions);
      setPathPrefix(retentionQuery.data.pathPrefix);
      setRetentionEnabled(retentionQuery.data.enabled);
    }
  }, [retentionQuery.data]);

  const promoteMut = useMutation({
    mutationFn: async () => unwrap(await promoteRepository({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['repository', id] }),
  });

  const updateSettingsMut = useMutation({
    mutationFn: async (patch: { anonymousRead?: boolean; online?: boolean }) =>
      unwrap(await updateRepository({ path: { id }, body: patch })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['repository', id] });
      void qc.invalidateQueries({ queryKey: ['repositories'] });
    },
  });

  const saveRetentionMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await upsertRepositoryRetention({
          path: { id },
          body: {
            enabled: retentionEnabled,
            maxAgeDays,
            keepLastVersions,
            pathPrefix,
          },
        }),
      ),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['repository', id, 'retention'] }),
  });

  const runRetentionMut = useMutation({
    mutationFn: async (dryRun: boolean) =>
      unwrap(await runRepositoryRetention({ path: { id }, body: { dryRun } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['repository', id] }),
  });

  const deleteAssetMut = useMutation({
    mutationFn: async (assetPath: string) =>
      unwrapVoid(await deleteRepositoryAsset({ path: { id }, query: { path: assetPath } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['repository', id] }),
  });

  const uploadMut = useMutation({
    mutationFn: async () => {
      const repo = repoQuery.data;
      if (!repo || !uploadFile) throw new Error('Select a file first');
      const targetPath = (uploadPath || uploadFile.name).replace(/^\/+/, '');
      const token = getStoredToken();
      const res = await fetch(`/repository/${encodeURIComponent(repo.name)}/${targetPath}`, {
        method: 'PUT',
        headers: token ? { Authorization: `Bearer ${token}` } : {},
        body: uploadFile,
      });
      if (!res.ok) {
        const text = await res.text();
        throw new Error(text || `Upload failed (${res.status})`);
      }
    },
    onSuccess: () => {
      setUploadPath('');
      setUploadFile(null);
      void qc.invalidateQueries({ queryKey: ['repository', id] });
    },
  });

  const repo = repoQuery.data;
  if (!repo) {
    return (
      <div className="text-sm" style={{ color: 'var(--text-muted)' }}>
        {t('common.loading')}
      </div>
    );
  }

  const handleUpload = (e: FormEvent) => {
    e.preventDefault();
    uploadMut.mutate();
  };

  const copySnippet = (title: string, content: string) => {
    void navigator.clipboard.writeText(content);
    setCopiedTitle(title);
    setTimeout(() => setCopiedTitle(''), 1600);
  };

  return (
    <div className="space-y-6">
      <div>
        <Link
          to={publicMode ? '/public' : '/repositories'}
          className="inline-flex items-center gap-1.5 text-xs font-medium transition-colors hover:text-blue-500"
          style={{ color: 'var(--text-muted)' }}
        >
          <ArrowLeft className="h-3.5 w-3.5" />
          {publicMode ? t('nav.publicBrowse') : t('repoDetail.back')}
        </Link>

        <div className="mt-3 flex flex-wrap items-center justify-between gap-4">
          <div className="flex items-center gap-3.5">
            <FormatIcon format={repo.format} size="lg" />
            <div>
              <div className="flex flex-wrap items-center gap-2">
                <h1 className="text-xl font-bold" style={{ color: 'var(--text-primary)' }}>
                  {repo.name}
                </h1>
                <RepoTypeBadge type={repo.type} />
                <AccessBadge anonymousRead={repo.anonymousRead} />
              </div>
              <p className="mt-1 font-mono text-xs" style={{ color: 'var(--text-muted)' }}>
                {repo.endpointUrl}
              </p>
            </div>
          </div>

          {canAdmin && repo.type === 'proxy' && (
            <Button
              variant="emerald"
              disabled={promoteMut.isPending}
              onClick={() => promoteMut.mutate()}
            >
              <ArrowUpRight className="h-3.5 w-3.5" />
              {t('repoDetail.promote')}
            </Button>
          )}
        </div>
      </div>

      <Tabs.Root defaultValue="assets" className="space-y-4">
        <Tabs.List
          className="flex flex-wrap gap-1 border-b"
          style={{ borderColor: 'var(--border-default)' }}
        >
          <TabTrigger value="assets">
            {t('repoDetail.tabAssets')} ({assetsQuery.data?.total ?? 0})
          </TabTrigger>
          <TabTrigger value="artifacts">
            {t('repoDetail.tabArtifacts')} ({artifactsQuery.data?.total ?? 0})
          </TabTrigger>
          <TabTrigger value="snippets">{t('repoDetail.tabSnippets')}</TabTrigger>
          {canAdmin && <TabTrigger value="retention">{t('repoDetail.tabRetention')}</TabTrigger>}
          {canAdmin && <TabTrigger value="settings">{t('repoDetail.tabSettings')}</TabTrigger>}
        </Tabs.List>

        <Tabs.Content value="assets" className="space-y-4">
          {canAdmin && repo.type === 'hosted' && (
            <form
              onSubmit={handleUpload}
              className="arka-surface grid grid-cols-1 items-end gap-3 rounded-xl p-4 md:grid-cols-12"
            >
              <TextInput
                label={t('repoDetail.uploadPath')}
                value={uploadPath}
                onChange={setUploadPath}
                placeholder="releases/v1.0.0/app.tar.gz"
                className="md:col-span-5"
              />
              <div className="md:col-span-5">
                <FileDropzone
                  file={uploadFile}
                  onFileChange={setUploadFile}
                  placeholder={t('repoDetail.dropzone')}
                />
              </div>
              <div className="md:col-span-2">
                <Button
                  type="submit"
                  variant="primary"
                  disabled={!uploadFile || uploadMut.isPending}
                  className="w-full"
                >
                  <Upload className="h-3.5 w-3.5" />
                  {uploadMut.isPending ? t('repoDetail.uploading') : t('repoDetail.uploadBtn')}
                </Button>
              </div>
              {uploadMut.isError && (
                <div className="text-xs text-rose-500 md:col-span-12">{uploadMut.error.message}</div>
              )}
            </form>
          )}

          <div className="arka-surface overflow-hidden rounded-xl">
            <table className="w-full text-left text-xs">
              <thead
                className="border-b uppercase"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-default)',
                  color: 'var(--text-muted)',
                }}
              >
                <tr>
                  <th className="px-4 py-3 font-semibold">Path</th>
                  <th className="px-4 py-3 font-semibold">Size</th>
                  <th className="px-4 py-3 font-semibold">SHA-256</th>
                  <th className="px-4 py-3 font-semibold">Updated</th>
                  <th className="px-4 py-3 text-right font-semibold">{t('repos.colActions')}</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
                {(assetsQuery.data?.items ?? []).length === 0 ? (
                  <tr>
                    <td colSpan={5} className="px-4 py-10 text-center" style={{ color: 'var(--text-muted)' }}>
                      {t('repoDetail.noAssets')}
                    </td>
                  </tr>
                ) : (
                  (assetsQuery.data?.items ?? []).map((a) => (
                    <tr
                      key={a.id}
                      className="transition-colors hover:bg-blue-500/5"
                      style={{ borderColor: 'var(--border-default)' }}
                    >
                      <td className="px-4 py-3 font-mono font-medium" style={{ color: 'var(--text-primary)' }}>
                        {a.path}
                      </td>
                      <td className="px-4 py-3" style={{ color: 'var(--text-secondary)' }}>
                        {formatBytes(a.sizeBytes)}
                      </td>
                      <td className="px-4 py-3 font-mono" style={{ color: 'var(--text-muted)' }}>
                        {a.sha256.slice(0, 16)}...
                      </td>
                      <td className="px-4 py-3" style={{ color: 'var(--text-muted)' }}>
                        {formatDate(a.updatedAt)}
                      </td>
                      <td className="px-4 py-3 text-right">
                        <div className="inline-flex items-center gap-1">
                          <a
                            href={`/repository/${encodeURIComponent(repo.name)}/${a.path}`}
                            className="rounded-lg p-1.5 transition-colors hover:bg-blue-500/15 hover:text-blue-500"
                            style={{ color: 'var(--text-secondary)' }}
                            title={t('common.download')}
                          >
                            <Download className="h-3.5 w-3.5" />
                          </a>
                          {canAdmin && repo.type === 'hosted' && (
                            <button
                              type="button"
                              onClick={() => deleteAssetMut.mutate(a.path)}
                              className="cursor-pointer rounded-lg p-1.5 transition-colors hover:bg-rose-500/15 hover:text-rose-500"
                              style={{ color: 'var(--text-muted)' }}
                              title={t('common.delete')}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </Tabs.Content>

        <Tabs.Content value="artifacts">
          <div className="arka-surface overflow-hidden rounded-xl">
            <table className="w-full text-left text-xs">
              <thead
                className="border-b uppercase"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-default)',
                  color: 'var(--text-muted)',
                }}
              >
                <tr>
                  <th className="px-4 py-3 font-semibold">Namespace / Group</th>
                  <th className="px-4 py-3 font-semibold">Name</th>
                  <th className="px-4 py-3 font-semibold">Version</th>
                  <th className="px-4 py-3 font-semibold">Updated</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
                {(artifactsQuery.data?.items ?? []).length === 0 ? (
                  <tr>
                    <td colSpan={4} className="px-4 py-10 text-center" style={{ color: 'var(--text-muted)' }}>
                      {t('repoDetail.noArtifacts')}
                    </td>
                  </tr>
                ) : (
                  (artifactsQuery.data?.items ?? []).map((art) => (
                    <tr key={art.id} style={{ borderColor: 'var(--border-default)' }}>
                      <td className="px-4 py-3 font-mono" style={{ color: 'var(--text-muted)' }}>
                        {art.namespace || '—'}
                      </td>
                      <td className="px-4 py-3 font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {art.name}
                      </td>
                      <td className="px-4 py-3 font-mono font-semibold text-blue-600 dark:text-blue-400">
                        {art.version}
                      </td>
                      <td className="px-4 py-3" style={{ color: 'var(--text-muted)' }}>
                        {formatDate(art.updatedAt)}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </Tabs.Content>

        <Tabs.Content value="snippets" className="space-y-4">
          {(snippetsQuery.data?.items ?? []).map((sn) => (
            <div key={sn.title} className="arka-surface rounded-xl p-4">
              <div className="flex items-start justify-between gap-2">
                <div>
                  <div className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {sn.title}
                  </div>
                  <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                    {sn.description}
                  </p>
                </div>
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => copySnippet(sn.title, sn.content)}
                >
                  {copiedTitle === sn.title ? (
                    <>
                      <Check className="h-3.5 w-3.5 text-emerald-500" />
                      {t('common.copied')}
                    </>
                  ) : (
                    <>
                      <Copy className="h-3.5 w-3.5" />
                      {t('common.copy')}
                    </>
                  )}
                </Button>
              </div>
              <pre
                className="mt-3 overflow-x-auto rounded-lg p-3.5 font-mono text-xs leading-relaxed"
                style={{ backgroundColor: 'var(--bg-code)', color: 'var(--text-code)' }}
              >
                {sn.content}
              </pre>
            </div>
          ))}
        </Tabs.Content>

        {canAdmin && (
          <Tabs.Content value="retention" className="space-y-4">
            <div className="arka-surface space-y-5 rounded-xl p-5">
              <div>
                <div className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {t('repoDetail.retentionTitle')}
                </div>
                {retentionQuery.data && (
                  <div className="mt-1 text-xs" style={{ color: 'var(--text-muted)' }}>
                    Last run: {formatDate(retentionQuery.data.lastRunAt)}
                  </div>
                )}
              </div>

              <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
                <NumberInput
                  label={t('repoDetail.keepLast')}
                  value={keepLastVersions}
                  onChange={setKeepLastVersions}
                  min={0}
                  max={10000}
                />
                <NumberInput
                  label={t('repoDetail.maxAge')}
                  value={maxAgeDays}
                  onChange={setMaxAgeDays}
                  min={0}
                  max={3650}
                  unit="d"
                />
                <TextInput
                  label={t('repoDetail.pathPrefix')}
                  value={pathPrefix}
                  onChange={setPathPrefix}
                  placeholder="snapshots/"
                />
              </div>

              <AppSwitch
                checked={retentionEnabled}
                onCheckedChange={setRetentionEnabled}
                label={t('repoDetail.enablePolicy')}
              />

              <div className="flex flex-wrap gap-2">
                <Button variant="primary" onClick={() => saveRetentionMut.mutate()}>
                  {saveRetentionMut.isPending ? t('common.saving') : t('common.save')}
                </Button>
                <Button variant="secondary" onClick={() => runRetentionMut.mutate(true)}>
                  {t('repoDetail.dryRun')}
                </Button>
                <Button variant="danger" onClick={() => runRetentionMut.mutate(false)}>
                  {t('repoDetail.execCleanup')}
                </Button>
              </div>

              {runRetentionMut.data && (
                <div
                  className="rounded-lg border p-3 text-xs"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-default)',
                    color: 'var(--text-primary)',
                  }}
                >
                  {runRetentionMut.data.dryRun ? 'Dry-Run' : 'Executed'}: evaluated{' '}
                  <b>{runRetentionMut.data.evaluatedCount}</b>, deleted{' '}
                  <b>{runRetentionMut.data.deletedAssets}</b> assets (
                  {formatBytes(runRetentionMut.data.reclaimedBytes)}).
                </div>
              )}
            </div>
          </Tabs.Content>
        )}

        {canAdmin && (
          <Tabs.Content value="settings" className="space-y-4">
            <div className="arka-surface space-y-5 rounded-xl p-5">
              <div className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                {t('repoDetail.settingsTitle')}
              </div>

              <div className="space-y-4">
                <div
                  className="rounded-xl border p-4"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-default)',
                  }}
                >
                  <AppSwitch
                    checked={repo.anonymousRead}
                    disabled={updateSettingsMut.isPending}
                    onCheckedChange={(checked) =>
                      updateSettingsMut.mutate({ anonymousRead: checked })
                    }
                    label={t('repos.fieldAnon')}
                    description={t('repos.fieldAnonHint')}
                  />
                </div>

                <div
                  className="rounded-xl border p-4"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-default)',
                  }}
                >
                  <AppSwitch
                    checked={repo.online}
                    disabled={updateSettingsMut.isPending}
                    onCheckedChange={(checked) => updateSettingsMut.mutate({ online: checked })}
                    label={t('repoDetail.onlineLabel')}
                    description={t('repoDetail.onlineHint')}
                  />
                </div>
              </div>
            </div>
          </Tabs.Content>
        )}
      </Tabs.Root>
    </div>
  );
}

function TabTrigger({ value, children }: { value: string; children: React.ReactNode }) {
  return (
    <Tabs.Trigger
      value={value}
      className="cursor-pointer border-b-2 border-transparent px-3.5 py-2.5 text-xs font-semibold transition-colors data-[state=active]:border-blue-600 data-[state=active]:text-blue-600 dark:data-[state=active]:border-blue-400 dark:data-[state=active]:text-blue-400"
      style={{ color: 'var(--text-muted)' }}
    >
      {children}
    </Tabs.Trigger>
  );
}
