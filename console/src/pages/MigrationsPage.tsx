import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Play, PlugZap, RefreshCw, RotateCcw, Sparkles, Trash2 } from 'lucide-react';
import {
  createMigrationSource,
  deleteMigrationSource,
  discoverMigrationSourceRepositories,
  listMigrationJobs,
  listMigrationSources,
  listRepositories,
  provisionFromMigrationSource,
  resumeMigrationJob,
  startMigrationJob,
  testMigrationSource,
} from '../client/sdk.gen';
import { formatBytes, formatDate, unwrap, unwrapVoid } from '../lib/api';

export function MigrationsPage() {
  const qc = useQueryClient();
  const [name, setName] = useState('');
  const [baseUrl, setBaseUrl] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [selectedSourceId, setSelectedSourceId] = useState('');
  const [targetByRemote, setTargetByRemote] = useState<Record<string, string>>({});

  const sourcesQuery = useQuery({
    queryKey: ['migrations', 'sources'],
    queryFn: async () => unwrap(await listMigrationSources()),
  });

  const jobsQuery = useQuery({
    queryKey: ['migrations', 'jobs'],
    refetchInterval: 4000,
    queryFn: async () => unwrap(await listMigrationJobs()),
  });

  const hostedReposQuery = useQuery({
    queryKey: ['repositories', 'hosted'],
    queryFn: async () => unwrap(await listRepositories({ query: { type: 'hosted' } })),
  });

  const discoveryQuery = useQuery({
    queryKey: ['migrations', 'discover', selectedSourceId],
    enabled: Boolean(selectedSourceId),
    queryFn: async () =>
      unwrap(await discoverMigrationSourceRepositories({ path: { id: selectedSourceId } })),
  });

  const createSrcMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createMigrationSource({
          body: { name, driver: 'nexus3', baseUrl, username, password },
        }),
      ),
    onSuccess: (created) => {
      setName('');
      setBaseUrl('');
      setUsername('');
      setPassword('');
      setSelectedSourceId(created.id);
      void qc.invalidateQueries({ queryKey: ['migrations', 'sources'] });
    },
  });

  const testSrcMut = useMutation({
    mutationFn: async (id: string) => unwrap(await testMigrationSource({ path: { id } })),
  });

  const deleteSrcMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteMigrationSource({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['migrations', 'sources'] }),
  });

  const provisionMut = useMutation({
    mutationFn: async (mode: 'hosted' | 'pull_through_proxy') =>
      unwrap(
        await provisionFromMigrationSource({
          path: { id: selectedSourceId },
          body: { mode, anonymousRead: true },
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['repositories'] });
    },
  });

  const startJobMut = useMutation({
    mutationFn: async (args: { sourceRepoName: string; targetRepoId: string; dryRun: boolean }) =>
      unwrap(
        await startMigrationJob({
          body: {
            sourceId: selectedSourceId,
            sourceRepoName: args.sourceRepoName,
            targetRepoId: args.targetRepoId,
            dryRun: args.dryRun,
          },
        }),
      ),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['migrations', 'jobs'] }),
  });

  const resumeJobMut = useMutation({
    mutationFn: async (jobId: string) => unwrap(await resumeMigrationJob({ path: { id: jobId } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['migrations', 'jobs'] }),
  });

  const handleAddSource = (e: FormEvent) => {
    e.preventDefault();
    createSrcMut.mutate();
  };

  const hostedRepos = hostedReposQuery.data?.items ?? [];

  return (
    <div className="space-y-8">
      <div>
        <h1 className="text-xl font-semibold tracking-tight text-zinc-100">Nexus 3 Migration</h1>
        <p className="mt-1 text-sm text-zinc-400">
          Discover repositories from Sonatype Nexus 3, batch-provision hosted or zero-downtime
          pull-through proxies, and run resumable SHA-256 verified imports.
        </p>
      </div>

      <section className="rounded-lg border border-zinc-800 bg-zinc-900/50 p-4">
        <h2 className="mb-3 text-sm font-medium text-zinc-200">Register Nexus 3 Source</h2>
        <form onSubmit={handleAddSource} className="grid grid-cols-1 gap-3 md:grid-cols-5">
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            required
            placeholder="prod-nexus"
            className="rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100"
          />
          <input
            type="url"
            value={baseUrl}
            onChange={(e) => setBaseUrl(e.target.value)}
            required
            placeholder="https://nexus.internal"
            className="rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100 md:col-span-2"
          />
          <input
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            placeholder="username"
            className="rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100"
          />
          <div className="flex gap-2">
            <input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              placeholder="password"
              className="min-w-0 flex-1 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100"
            />
            <button
              type="submit"
              disabled={createSrcMut.isPending}
              className="rounded-md bg-indigo-500 px-3 py-2 text-xs font-medium text-white hover:bg-indigo-400"
            >
              Add
            </button>
          </div>
        </form>
      </section>

      <section className="space-y-3">
        <h2 className="text-sm font-medium text-zinc-200">Configured Sources</h2>
        <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
          {(sourcesQuery.data?.items ?? []).map((src) => (
            <div
              key={src.id}
              className={`rounded-lg border p-4 ${
                selectedSourceId === src.id
                  ? 'border-indigo-500 bg-indigo-500/5'
                  : 'border-zinc-800 bg-zinc-900/40'
              }`}
            >
              <div className="flex items-center justify-between">
                <div>
                  <div className="font-medium text-zinc-100">{src.name}</div>
                  <div className="font-mono text-xs text-zinc-400">{src.baseUrl}</div>
                </div>
                <div className="flex items-center gap-1">
                  <button
                    type="button"
                    onClick={() => testSrcMut.mutate(src.id)}
                    className="rounded border border-zinc-700 px-2 py-1 text-xs text-zinc-300 hover:bg-zinc-800"
                  >
                    <PlugZap className="mr-1 inline h-3 w-3" />
                    Test
                  </button>
                  <button
                    type="button"
                    onClick={() => setSelectedSourceId(src.id)}
                    className="rounded bg-zinc-800 px-2.5 py-1 text-xs text-zinc-100 hover:bg-zinc-700"
                  >
                    Discover
                  </button>
                  <button
                    type="button"
                    onClick={() => deleteSrcMut.mutate(src.id)}
                    className="rounded p-1 text-zinc-500 hover:text-red-400"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
              {testSrcMut.data && (
                <div className="mt-2 text-xs text-zinc-400">
                  Last check: {testSrcMut.data.ok ? 'OK' : `Failed (${testSrcMut.data.message})`}
                </div>
              )}
            </div>
          ))}
        </div>
      </section>

      {selectedSourceId && (
        <section className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-sm font-medium text-zinc-200">Discovered Nexus Repositories</h2>
            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={provisionMut.isPending}
                onClick={() => provisionMut.mutate('hosted')}
                className="inline-flex items-center gap-1 rounded-md border border-indigo-500/30 bg-indigo-500/15 px-2.5 py-1.5 text-xs font-medium text-indigo-200 hover:bg-indigo-500/25"
              >
                <Sparkles className="h-3.5 w-3.5" /> Provision All Hosted
              </button>
              <button
                type="button"
                disabled={provisionMut.isPending}
                onClick={() => provisionMut.mutate('pull_through_proxy')}
                className="inline-flex items-center gap-1 rounded-md border border-emerald-500/30 bg-emerald-500/15 px-2.5 py-1.5 text-xs font-medium text-emerald-200 hover:bg-emerald-500/25"
              >
                <Sparkles className="h-3.5 w-3.5" /> Provision Pull-Through Proxies
              </button>
              <button
                type="button"
                onClick={() => void discoveryQuery.refetch()}
                className="inline-flex items-center gap-1 text-xs text-zinc-400 hover:text-zinc-200"
              >
                <RefreshCw className="h-3 w-3" /> Refresh
              </button>
            </div>
          </div>

          {provisionMut.data && (
            <div className="rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-200">
              Batch provision ({provisionMut.data.mode}): created {provisionMut.data.created},
              skipped existing {provisionMut.data.skipped}, unsupported{' '}
              {provisionMut.data.unsupported}.
            </div>
          )}

          <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-zinc-800 bg-zinc-900/80 uppercase text-zinc-400">
                <tr>
                  <th className="px-4 py-2.5">Source Repo</th>
                  <th className="px-4 py-2.5">Format</th>
                  <th className="px-4 py-2.5">Target Arka Hosted Repo</th>
                  <th className="px-4 py-2.5 text-right">Sync</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-800/70">
                {(discoveryQuery.data?.items ?? []).map((remote) => {
                  const matchingTargets = hostedRepos.filter((r) => r.format === remote.format);
                  const chosenTarget = targetByRemote[remote.name] ?? matchingTargets[0]?.id ?? '';
                  return (
                    <tr key={remote.name}>
                      <td className="px-4 py-2.5 font-medium text-zinc-200">{remote.name}</td>
                      <td className="px-4 py-2.5 font-mono text-zinc-400">
                        {remote.rawFormat} → {remote.format || 'unsupported'}
                      </td>
                      <td className="px-4 py-2.5">
                        {remote.supported ? (
                          <select
                            value={chosenTarget}
                            onChange={(e) =>
                              setTargetByRemote((prev) => ({
                                ...prev,
                                [remote.name]: e.target.value,
                              }))
                            }
                            className="rounded border border-zinc-700 bg-zinc-950 px-2 py-1 text-xs text-zinc-200"
                          >
                            {matchingTargets.map((t) => (
                              <option key={t.id} value={t.id}>
                                {t.name}
                              </option>
                            ))}
                          </select>
                        ) : (
                          <span className="text-zinc-500">{remote.unsupported}</span>
                        )}
                      </td>
                      <td className="px-4 py-2.5 text-right">
                        {remote.supported && chosenTarget && (
                          <button
                            type="button"
                            onClick={() =>
                              startJobMut.mutate({
                                sourceRepoName: remote.name,
                                targetRepoId: chosenTarget,
                                dryRun: false,
                              })
                            }
                            className="inline-flex items-center gap-1 rounded bg-indigo-500 px-2.5 py-1 text-xs font-medium text-white hover:bg-indigo-400"
                          >
                            <Play className="h-3 w-3" /> Import
                          </button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </section>
      )}

      <section className="space-y-3">
        <h2 className="text-sm font-medium text-zinc-200">Migration Jobs</h2>
        <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
          <table className="w-full text-left text-xs">
            <thead className="border-b border-zinc-800 bg-zinc-900/80 uppercase text-zinc-400">
              <tr>
                <th className="px-4 py-2.5">Source Repo</th>
                <th className="px-4 py-2.5">Status</th>
                <th className="px-4 py-2.5">Discovered / Imported / Skipped / Failed</th>
                <th className="px-4 py-2.5">Transferred</th>
                <th className="px-4 py-2.5">Started</th>
                <th className="px-4 py-2.5 text-right">Action</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-800/70">
              {(jobsQuery.data?.items ?? []).map((j) => (
                <tr key={j.id}>
                  <td className="px-4 py-2.5 font-medium text-zinc-200">{j.sourceRepoName}</td>
                  <td className="px-4 py-2.5 capitalize text-indigo-300">{j.status}</td>
                  <td className="px-4 py-2.5 font-mono text-zinc-300">
                    {j.totalDiscovered} / {j.importedCount} / {j.skippedCount} / {j.failedCount}
                  </td>
                  <td className="px-4 py-2.5 text-zinc-400">{formatBytes(j.bytesTransferred)}</td>
                  <td className="px-4 py-2.5 text-zinc-500">{formatDate(j.startedAt)}</td>
                  <td className="px-4 py-2.5 text-right">
                    {(j.status === 'failed' || j.status === 'canceled') && (
                      <button
                        type="button"
                        onClick={() => resumeJobMut.mutate(j.id)}
                        className="inline-flex items-center gap-1 rounded border border-amber-500/40 bg-amber-500/10 px-2 py-1 text-xs text-amber-300 hover:bg-amber-500/20"
                      >
                        <RotateCcw className="h-3 w-3" /> Resume
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
