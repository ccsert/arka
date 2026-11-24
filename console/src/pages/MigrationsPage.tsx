import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Globe,
  Lock,
  Play,
  PlugZap,
  RefreshCw,
  RotateCcw,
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
    <div>
      <div className="border-b px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
        <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
          {t('mig.title')}
        </h1>
        <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('mig.subtitle')}
        </p>
      </div>

      {/* Add Source inline form */}
      <form
        onSubmit={handleAddSource}
        className="grid grid-cols-1 gap-2.5 border-b px-6 py-4 md:grid-cols-12"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <TextInput value={name} onChange={setName} required placeholder="prod-nexus" className="md:col-span-2" />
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
          <Button type="submit" variant="primary" disabled={createSrcMut.isPending} className="w-full">
            {t('mig.addBtn')}
          </Button>
        </div>
      </form>

      {/* Sources list */}
      <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
        <div
          className="border-b px-6 py-2 text-xs font-medium"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {t('mig.sourcesTitle')}
        </div>
        {(sourcesQuery.data?.items ?? []).length === 0 ? (
          <div className="px-6 py-8 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('mig.noSources')}
          </div>
        ) : (
          <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(sourcesQuery.data?.items ?? []).map((src) => {
              const selected = selectedSourceId === src.id;
              return (
                <div
                  key={src.id}
                  className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3"
                  style={{
                    borderColor: 'var(--border-subtle)',
                    backgroundColor: selected ? 'var(--bg-active)' : undefined,
                  }}
                >
                  <div className="flex min-w-0 items-center gap-3">
                    <span className="text-[13px] font-medium" style={{ color: 'var(--text-primary)' }}>
                      {src.name}
                    </span>
                    <span className="truncate font-mono text-xs" style={{ color: 'var(--text-muted)' }}>
                      {src.baseUrl}
                    </span>
                    {testSrcMut.data && (
                      <span className="text-xs" style={{ color: 'var(--text-secondary)' }}>
                        {testSrcMut.data.ok ? '· OK' : `· ${testSrcMut.data.message}`}
                      </span>
                    )}
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <Button size="sm" variant="secondary" onClick={() => testSrcMut.mutate(src.id)}>
                      <PlugZap className="h-3 w-3" /> {t('mig.test')}
                    </Button>
                    <Button size="sm" variant="primary" onClick={() => setSelectedSourceId(src.id)}>
                      {t('mig.discover')}
                    </Button>
                    <button
                      type="button"
                      onClick={() => deleteSrcMut.mutate(src.id)}
                      className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                      style={{ color: 'var(--text-muted)' }}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Discovered repositories */}
      {selectedSourceId && (
        <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
          <div
            className="flex flex-wrap items-center justify-between gap-2 border-b px-6 py-2"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
            }}
          >
            <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('mig.discoveredTitle')}
            </span>
            <div className="flex flex-wrap items-center gap-1.5">
              <Button
                size="sm"
                variant="primary"
                disabled={provisionMut.isPending}
                onClick={() => provisionMut.mutate('hosted')}
              >
                {t('mig.provisionHosted')}
              </Button>
              <Button
                size="sm"
                variant="secondary"
                disabled={provisionMut.isPending}
                onClick={() => provisionMut.mutate('pull_through_proxy')}
              >
                {t('mig.provisionProxy')}
              </Button>
              <Button size="sm" variant="ghost" onClick={() => void discoveryQuery.refetch()}>
                <RefreshCw className="h-3.5 w-3.5" />
              </Button>
            </div>
          </div>

          {provisionMut.data && (
            <div
              className="border-b px-6 py-2 text-xs"
              style={{
                backgroundColor: 'var(--accent-soft)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-primary)',
              }}
            >
              Provision ({provisionMut.data.mode}): created <b>{provisionMut.data.created}</b>,
              skipped <b>{provisionMut.data.skipped}</b>, unsupported <b>{provisionMut.data.unsupported}</b>.
            </div>
          )}

          <table className="w-full text-left text-xs">
            <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {(discoveryQuery.data?.items ?? []).map((remote) => {
                const matchingTargets = hostedRepos.filter((r) => r.format === remote.format);
                const chosenTarget = targetByRemote[remote.name] ?? matchingTargets[0]?.id ?? '';
                return (
                  <tr key={remote.name} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                    <td className="px-6 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                      {remote.name}
                    </td>
                    <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-muted)' }}>
                      <span className="inline-flex items-center gap-2">
                        {remote.format && <FormatIcon format={remote.format} size="sm" />}
                        {remote.rawFormat} → {remote.format || 'unsupported'}
                      </span>
                    </td>
                    <td className="px-4 py-2.5">
                      {remote.supported ? (
                        matchingTargets.length > 0 ? (
                          <AppSelect
                            value={chosenTarget}
                            onValueChange={(val) =>
                              setTargetByRemote((prev) => ({ ...prev, [remote.name]: val }))
                            }
                            options={matchingTargets.map((m) => ({ value: m.id, label: m.name }))}
                            className="w-52"
                          />
                        ) : (
                          <span style={{ color: 'var(--text-muted)' }}>—</span>
                        )
                      ) : (
                        <span style={{ color: 'var(--text-muted)' }}>{remote.unsupported}</span>
                      )}
                    </td>
                    <td className="px-6 py-2.5 text-right">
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
        </section>
      )}

      {/* Jobs */}
      <section>
        <div
          className="border-b px-6 py-2 text-xs font-medium"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {t('mig.jobsTitle')}
        </div>
        <table className="w-full text-left text-xs">
          <thead
            className="border-b text-[11px] font-medium uppercase tracking-wider"
            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
          >
            <tr>
              <th className="px-6 py-2.5">Source Repo</th>
              <th className="px-4 py-2.5">Status</th>
              <th className="px-4 py-2.5">Disc / Imp / Skip / Fail</th>
              <th className="px-4 py-2.5">Transferred</th>
              <th className="px-4 py-2.5">Started</th>
              <th className="px-6 py-2.5 text-right">{t('repos.colActions')}</th>
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(jobsQuery.data?.items ?? []).length === 0 ? (
              <tr>
                <td colSpan={6} className="px-6 py-10 text-center" style={{ color: 'var(--text-muted)' }}>
                  {t('mig.noJobs')}
                </td>
              </tr>
            ) : (
              (jobsQuery.data?.items ?? []).map((j) => (
                <tr key={j.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                  <td className="px-6 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                    {j.sourceRepoName}
                  </td>
                  <td className="px-4 py-2.5 capitalize" style={{ color: 'var(--accent-text)' }}>
                    {j.status}
                  </td>
                  <td className="tabular-nums px-4 py-2.5 font-mono" style={{ color: 'var(--text-secondary)' }}>
                    {j.totalDiscovered} / {j.importedCount} / {j.skippedCount} / {j.failedCount}
                  </td>
                  <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                    {formatBytes(j.bytesTransferred)}
                  </td>
                  <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                    {formatDate(j.startedAt)}
                  </td>
                  <td className="px-6 py-2.5 text-right">
                    {(j.status === 'failed' || j.status === 'canceled') && (
                      <Button size="sm" variant="secondary" onClick={() => resumeJobMut.mutate(j.id)}>
                        <RotateCcw className="h-3 w-3" /> {t('mig.resume')}
                      </Button>
                    )}
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </section>
    </div>
  );
}
