import { useState, type FormEvent } from 'react';
import { Link, useParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, ArrowUpRight, Download, Trash2, Upload } from 'lucide-react';
import {
  deleteRepositoryAsset,
  getRepository,
  getRepositoryRetention,
  getRepositorySnippets,
  listRepositoryArtifacts,
  listRepositoryAssets,
  promoteRepository,
  runRepositoryRetention,
  upsertRepositoryRetention,
} from '../client/sdk.gen';
import { formatBytes, formatDate, getStoredToken, unwrap, unwrapVoid } from '../lib/api';

export function RepositoryDetailPage() {
  const { id = '' } = useParams();
  const qc = useQueryClient();
  const [uploadPath, setUploadPath] = useState('');
  const [uploadFile, setUploadFile] = useState<File | null>(null);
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
    enabled: Boolean(id),
    retry: false,
    queryFn: async () => unwrap(await getRepositoryRetention({ path: { id } })),
  });

  const promoteMut = useMutation({
    mutationFn: async () => unwrap(await promoteRepository({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['repository', id] }),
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
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['repository', id] });
    },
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
    return <div className="text-sm text-zinc-400">Loading repository...</div>;
  }

  const handleUpload = (e: FormEvent) => {
    e.preventDefault();
    uploadMut.mutate();
  };

  return (
    <div className="space-y-6">
      <div>
        <Link
          to="/repositories"
          className="inline-flex items-center gap-1 text-xs text-zinc-400 hover:text-zinc-200"
        >
          <ArrowLeft className="h-3.5 w-3.5" /> Back to Repositories
        </Link>
        <div className="mt-2 flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-xl font-semibold text-zinc-100">{repo.name}</h1>
            <p className="mt-1 font-mono text-xs text-zinc-400">{repo.endpointUrl}</p>
          </div>
          <div className="flex items-center gap-2 text-xs">
            {repo.type === 'proxy' && (
              <button
                type="button"
                disabled={promoteMut.isPending}
                onClick={() => promoteMut.mutate()}
                className="inline-flex items-center gap-1 rounded-md border border-emerald-500/30 bg-emerald-500/15 px-3 py-1 font-medium text-emerald-200 hover:bg-emerald-500/25"
              >
                <ArrowUpRight className="h-3.5 w-3.5" /> Promote to Hosted
              </button>
            )}
            <span className="rounded bg-zinc-800 px-2.5 py-1 font-mono text-zinc-200">
              {repo.format}
            </span>
            <span className="rounded bg-zinc-800 px-2.5 py-1 capitalize text-zinc-200">
              {repo.type}
            </span>
          </div>
        </div>
      </div>

      <Tabs.Root defaultValue="assets" className="space-y-4">
        <Tabs.List className="flex gap-1 border-b border-zinc-800">
          <TabTrigger value="assets">Assets ({assetsQuery.data?.total ?? 0})</TabTrigger>
          <TabTrigger value="artifacts">Artifacts ({artifactsQuery.data?.total ?? 0})</TabTrigger>
          <TabTrigger value="snippets">Client Setup</TabTrigger>
          <TabTrigger value="retention">Retention</TabTrigger>
        </Tabs.List>

        <Tabs.Content value="assets" className="space-y-4">
          {repo.type === 'hosted' && (
            <form
              onSubmit={handleUpload}
              className="flex flex-wrap items-end gap-3 rounded-lg border border-zinc-800 bg-zinc-900/50 p-4"
            >
              <div className="min-w-56 flex-1">
                <label className="mb-1 block text-xs text-zinc-400">
                  Target path (e.g. com/acme/demo/1.0.0/demo-1.0.0.jar)
                </label>
                <input
                  value={uploadPath}
                  onChange={(e) => setUploadPath(e.target.value)}
                  placeholder="releases/v1.0.0/app.tar.gz"
                  className="w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
                />
              </div>
              <div>
                <label className="mb-1 block text-xs text-zinc-400">File</label>
                <input
                  type="file"
                  onChange={(e) => setUploadFile(e.target.files?.[0] ?? null)}
                  className="text-xs text-zinc-300"
                />
              </div>
              <button
                type="submit"
                disabled={!uploadFile || uploadMut.isPending}
                className="inline-flex items-center gap-1.5 rounded-md bg-indigo-500 px-3.5 py-2 text-xs font-medium text-white hover:bg-indigo-400 disabled:opacity-50"
              >
                <Upload className="h-3.5 w-3.5" />
                {uploadMut.isPending ? 'Uploading...' : 'Upload'}
              </button>
              {uploadMut.isError && (
                <div className="w-full text-xs text-red-400">{uploadMut.error.message}</div>
              )}
            </form>
          )}

          <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-zinc-800 bg-zinc-900/80 uppercase text-zinc-400">
                <tr>
                  <th className="px-4 py-2.5">Path</th>
                  <th className="px-4 py-2.5">Size</th>
                  <th className="px-4 py-2.5">SHA-256</th>
                  <th className="px-4 py-2.5">Updated</th>
                  <th className="px-4 py-2.5 text-right">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-800/70">
                {(assetsQuery.data?.items ?? []).map((a) => (
                  <tr key={a.id} className="hover:bg-zinc-800/30">
                    <td className="px-4 py-2.5 font-mono text-zinc-200">{a.path}</td>
                    <td className="px-4 py-2.5 text-zinc-400">{formatBytes(a.sizeBytes)}</td>
                    <td className="px-4 py-2.5 font-mono text-zinc-400">
                      {a.sha256.slice(0, 16)}...
                    </td>
                    <td className="px-4 py-2.5 text-zinc-500">{formatDate(a.updatedAt)}</td>
                    <td className="px-4 py-2.5 text-right">
                      <div className="inline-flex items-center gap-1">
                        <a
                          href={`/repository/${encodeURIComponent(repo.name)}/${a.path}`}
                          className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-100"
                          title="Download"
                        >
                          <Download className="h-3.5 w-3.5" />
                        </a>
                        {repo.type === 'hosted' && (
                          <button
                            type="button"
                            onClick={() => deleteAssetMut.mutate(a.path)}
                            className="rounded p-1 text-zinc-500 hover:bg-red-500/10 hover:text-red-400"
                            title="Delete asset"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Tabs.Content>

        <Tabs.Content value="artifacts">
          <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-zinc-800 bg-zinc-900/80 uppercase text-zinc-400">
                <tr>
                  <th className="px-4 py-2.5">Namespace / Group</th>
                  <th className="px-4 py-2.5">Name</th>
                  <th className="px-4 py-2.5">Version</th>
                  <th className="px-4 py-2.5">Updated</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-800/70">
                {(artifactsQuery.data?.items ?? []).map((art) => (
                  <tr key={art.id}>
                    <td className="px-4 py-2.5 font-mono text-zinc-400">{art.namespace || '—'}</td>
                    <td className="px-4 py-2.5 font-medium text-zinc-200">{art.name}</td>
                    <td className="px-4 py-2.5 font-mono text-indigo-300">{art.version}</td>
                    <td className="px-4 py-2.5 text-zinc-500">{formatDate(art.updatedAt)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Tabs.Content>

        <Tabs.Content value="snippets" className="space-y-4">
          {(snippetsQuery.data?.items ?? []).map((sn) => (
            <div key={sn.title} className="rounded-lg border border-zinc-800 bg-zinc-900/50 p-4">
              <div className="text-sm font-medium text-zinc-100">{sn.title}</div>
              <p className="mt-0.5 text-xs text-zinc-400">{sn.description}</p>
              <pre className="mt-3 overflow-x-auto rounded-md border border-zinc-800 bg-zinc-950 p-3 font-mono text-xs text-zinc-200">
                {sn.content}
              </pre>
            </div>
          ))}
        </Tabs.Content>

        <Tabs.Content value="retention" className="space-y-4">
          <div className="rounded-lg border border-zinc-800 bg-zinc-900/50 p-4 space-y-4">
            <div className="text-sm font-medium text-zinc-100">Retention Policy</div>
            {retentionQuery.data && (
              <div className="text-xs text-zinc-400">
                Active policy: keep last {retentionQuery.data.keepLastVersions}, max age{' '}
                {retentionQuery.data.maxAgeDays}d, last run{' '}
                {formatDate(retentionQuery.data.lastRunAt)}
              </div>
            )}
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div>
                <label className="mb-1 block text-xs text-zinc-400">Keep Last N Assets</label>
                <input
                  type="number"
                  min={0}
                  value={keepLastVersions}
                  onChange={(e) => setKeepLastVersions(Number(e.target.value))}
                  className="w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
                />
              </div>
              <div>
                <label className="mb-1 block text-xs text-zinc-400">Max Age (Days, 0=any)</label>
                <input
                  type="number"
                  min={0}
                  value={maxAgeDays}
                  onChange={(e) => setMaxAgeDays(Number(e.target.value))}
                  className="w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
                />
              </div>
              <div>
                <label className="mb-1 block text-xs text-zinc-400">Path Prefix Filter</label>
                <input
                  value={pathPrefix}
                  onChange={(e) => setPathPrefix(e.target.value)}
                  placeholder="snapshots/"
                  className="w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
                />
              </div>
            </div>
            <label className="flex items-center gap-2 text-xs text-zinc-300">
              <input
                type="checkbox"
                checked={retentionEnabled}
                onChange={(e) => setRetentionEnabled(e.target.checked)}
              />
              Enable retention policy
            </label>
            <div className="flex flex-wrap gap-2">
              <button
                type="button"
                onClick={() => saveRetentionMut.mutate()}
                className="rounded-md bg-indigo-500 px-3.5 py-1.5 text-xs font-medium text-white hover:bg-indigo-400"
              >
                Save Policy
              </button>
              <button
                type="button"
                onClick={() => runRetentionMut.mutate(true)}
                className="rounded-md border border-zinc-700 px-3.5 py-1.5 text-xs font-medium text-zinc-200 hover:bg-zinc-800"
              >
                Dry-Run Sweep
              </button>
              <button
                type="button"
                onClick={() => runRetentionMut.mutate(false)}
                className="rounded-md border border-red-500/40 bg-red-500/10 px-3.5 py-1.5 text-xs font-medium text-red-300 hover:bg-red-500/20"
              >
                Execute Cleanup
              </button>
            </div>
            {runRetentionMut.data && (
              <div className="rounded-md border border-zinc-800 bg-zinc-950 p-3 text-xs text-zinc-300">
                {runRetentionMut.data.dryRun ? 'Dry-run' : 'Executed'}: evaluated{' '}
                {runRetentionMut.data.evaluatedCount}, matched/deleted{' '}
                {runRetentionMut.data.deletedAssets} assets (
                {formatBytes(runRetentionMut.data.reclaimedBytes)}).
              </div>
            )}
          </div>
        </Tabs.Content>
      </Tabs.Root>
    </div>
  );
}

function TabTrigger({ value, children }: { value: string; children: React.ReactNode }) {
  return (
    <Tabs.Trigger
      value={value}
      className="border-b-2 border-transparent px-3 py-2 text-xs font-medium text-zinc-400 hover:text-zinc-200 data-[state=active]:border-indigo-500 data-[state=active]:text-zinc-100"
    >
      {children}
    </Tabs.Trigger>
  );
}
