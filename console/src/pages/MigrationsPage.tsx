import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Globe,
  Lock,
  Play,
  PlugZap,
  RefreshCw,
  RotateCcw,
  Sparkles,
  Trash2,
  User,
} from 'lucide-react';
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
import { Button } from '../components/ui/Button';
import { FormatIcon } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { AppSelect } from '../components/ui/Select';
import { formatBytes, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function MigrationsPage() {
  const { t } = useI18n();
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
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['repositories'] }),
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
        <h1 className="text-2xl font-bold tracking-tight" style={{ color: 'var(--text-primary)' }}>
          {t('mig.title')}
        </h1>
        <p className="mt-1 text-sm" style={{ color: 'var(--text-muted)' }}>
          {t('mig.subtitle')}
        </p>
      </div>

      <section className="arka-surface rounded-xl p-5">
        <h2 className="mb-3.5 text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
          {t('mig.addTitle')}
        </h2>
        <form onSubmit={handleAddSource} className="grid grid-cols-1 gap-3 md:grid-cols-12">
          <TextInput
            value={name}
            onChange={setName}
            required
            placeholder="prod-nexus"
            className="md:col-span-2"
          />
          <TextInput
            type="url"
            value={baseUrl}
            onChange={setBaseUrl}
            required
            placeholder="https://nexus.internal"
            leftIcon={<Globe className="h-3.5 w-3.5" />}
            className="md:col-span-4"
          />
          <TextInput
            value={username}
            onChange={setUsername}
            placeholder="username"
            leftIcon={<User className="h-3.5 w-3.5" />}
            className="md:col-span-2"
          />
          <TextInput
            type="password"
            value={password}
            onChange={setPassword}
            placeholder="password"
            leftIcon={<Lock className="h-3.5 w-3.5" />}
            className="md:col-span-2"
          />
          <div className="md:col-span-2">
            <Button
              type="submit"
              variant="primary"
              disabled={createSrcMut.isPending}
              className="w-full"
            >
              {t('mig.addBtn')}
            </Button>
          </div>
        </form>
      </section>

      <section className="space-y-3">
        <h2 className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
          {t('mig.sourcesTitle')}
        </h2>
        {(sourcesQuery.data?.items ?? []).length === 0 ? (
          <div className="arka-surface rounded-xl p-6 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('mig.noSources')}
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
            {(sourcesQuery.data?.items ?? []).map((src) => {
              const selected = selectedSourceId === src.id;
              return (
                <div
                  key={src.id}
                  className="arka-surface rounded-xl p-4 transition-all"
                  style={{
                    borderColor: selected ? 'var(--accent)' : 'var(--border-default)',
                    backgroundColor: selected ? 'var(--accent-soft)' : 'var(--bg-surface)',
                  }}
                >
                  <div className="flex items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {src.name}
                      </div>
                      <div className="truncate font-mono text-xs" style={{ color: 'var(--text-muted)' }}>
                        {src.baseUrl}
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <Button size="sm" variant="secondary" onClick={() => testSrcMut.mutate(src.id)}>
                        <PlugZap className="h-3.5 w-3.5 text-amber-500" />
                        {t('mig.test')}
                      </Button>
                      <Button size="sm" variant="primary" onClick={() => setSelectedSourceId(src.id)}>
                        {t('mig.discover')}
                      </Button>
                      <button
                        type="button"
                        onClick={() => deleteSrcMut.mutate(src.id)}
                        className="cursor-pointer rounded-lg p-1.5 hover:bg-rose-500/15 hover:text-rose-500"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                  {testSrcMut.data && (
                    <div className="mt-2 text-xs" style={{ color: 'var(--text-secondary)' }}>
                      {testSrcMut.data.ok ? '✓ Connected' : `✗ ${testSrcMut.data.message}`}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>

      {selectedSourceId && (
        <section className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
              {t('mig.discoveredTitle')}
            </h2>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                size="sm"
                variant="primary"
                disabled={provisionMut.isPending}
                onClick={() => provisionMut.mutate('hosted')}
              >
                <Sparkles className="h-3.5 w-3.5" /> {t('mig.provisionHosted')}
              </Button>
              <Button
                size="sm"
                variant="emerald"
                disabled={provisionMut.isPending}
                onClick={() => provisionMut.mutate('pull_through_proxy')}
              >
                <Sparkles className="h-3.5 w-3.5" /> {t('mig.provisionProxy')}
              </Button>
              <Button size="sm" variant="secondary" onClick={() => void discoveryQuery.refetch()}>
                <RefreshCw className="h-3.5 w-3.5" /> {t('common.refresh')}
              </Button>
            </div>
          </div>

          {provisionMut.data && (
            <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/12 px-4 py-2.5 text-xs font-medium text-emerald-700 dark:text-emerald-300">
              Batch provision ({provisionMut.data.mode}): created {provisionMut.data.created},
              skipped {provisionMut.data.skipped}, unsupported {provisionMut.data.unsupported}.
            </div>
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
                  <th className="px-4 py-3 font-semibold">Source Repo</th>
                  <th className="px-4 py-3 font-semibold">Format</th>
                  <th className="px-4 py-3 font-semibold">Target Hosted Repo</th>
                  <th className="px-4 py-3 text-right font-semibold">Sync</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
                {(discoveryQuery.data?.items ?? []).map((remote) => {
                  const matchingTargets = hostedRepos.filter((r) => r.format === remote.format);
                  const chosenTarget = targetByRemote[remote.name] ?? matchingTargets[0]?.id ?? '';
                  return (
                    <tr key={remote.name} style={{ borderColor: 'var(--border-default)' }}>
                      <td className="px-4 py-3 font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {remote.name}
                      </td>
                      <td className="px-4 py-3">
                        <div className="flex items-center gap-2 font-mono" style={{ color: 'var(--text-secondary)' }}>
                          {remote.format && <FormatIcon format={remote.format} size="sm" />}
                          <span>
                            {remote.rawFormat} → {remote.format || 'unsupported'}
                          </span>
                        </div>
                      </td>
                      <td className="px-4 py-3">
                        {remote.supported ? (
                          matchingTargets.length > 0 ? (
                            <AppSelect
                              value={chosenTarget}
                              onValueChange={(val) =>
                                setTargetByRemote((prev) => ({ ...prev, [remote.name]: val }))
                              }
                              options={matchingTargets.map((m) => ({
                                value: m.id,
                                label: m.name,
                              }))}
                              className="w-52"
                            />
                          ) : (
                            <span style={{ color: 'var(--text-muted)' }}>
                              Click &quot;{t('mig.provisionHosted')}&quot;
                            </span>
                          )
                        ) : (
                          <span style={{ color: 'var(--text-muted)' }}>{remote.unsupported}</span>
                        )}
                      </td>
                      <td className="px-4 py-3 text-right">
                        {remote.supported && chosenTarget && (
                          <Button
                            size="sm"
                            variant="primary"
                            onClick={() =>
                              startJobMut.mutate({
                                sourceRepoName: remote.name,
                                targetRepoId: chosenTarget,
                                dryRun: false,
                              })
                            }
                          >
                            <Play className="h-3 w-3" /> {t('mig.import')}
                          </Button>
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
        <h2 className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
          {t('mig.jobsTitle')}
        </h2>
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
                <th className="px-4 py-3 font-semibold">Source Repo</th>
                <th className="px-4 py-3 font-semibold">Status</th>
                <th className="px-4 py-3 font-semibold">Discovered / Imported / Skipped / Failed</th>
                <th className="px-4 py-3 font-semibold">Transferred</th>
                <th className="px-4 py-3 font-semibold">Started</th>
                <th className="px-4 py-3 text-right font-semibold">{t('repos.colActions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
              {(jobsQuery.data?.items ?? []).length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-4 py-8 text-center" style={{ color: 'var(--text-muted)' }}>
                    {t('mig.noJobs')}
                  </td>
                </tr>
              ) : (
                (jobsQuery.data?.items ?? []).map((j) => (
                  <tr key={j.id} style={{ borderColor: 'var(--border-default)' }}>
                    <td className="px-4 py-3 font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {j.sourceRepoName}
                    </td>
                    <td className="px-4 py-3">
                      <span className="rounded-full bg-blue-500/12 px-2.5 py-0.5 font-medium capitalize text-blue-600 dark:text-blue-400">
                        {j.status}
                      </span>
                    </td>
                    <td className="px-4 py-3 font-mono" style={{ color: 'var(--text-secondary)' }}>
                      {j.totalDiscovered} / {j.importedCount} / {j.skippedCount} / {j.failedCount}
                    </td>
                    <td className="px-4 py-3" style={{ color: 'var(--text-muted)' }}>
                      {formatBytes(j.bytesTransferred)}
                    </td>
                    <td className="px-4 py-3" style={{ color: 'var(--text-muted)' }}>
                      {formatDate(j.startedAt)}
                    </td>
                    <td className="px-4 py-3 text-right">
                      {(j.status === 'failed' || j.status === 'canceled') && (
                        <Button
                          size="sm"
                          variant="secondary"
                          onClick={() => resumeJobMut.mutate(j.id)}
                        >
                          <RotateCcw className="h-3 w-3 text-amber-500" /> {t('mig.resume')}
                        </Button>
                      )}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
