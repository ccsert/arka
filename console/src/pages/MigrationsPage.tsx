import { useState, type FormEvent } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  Globe,
  Lock,
  Play,
  PlugZap,
  Plus,
  RefreshCw,
  RotateCcw,
  ShieldCheck,
  Trash2,
  User,
  X,
} from 'lucide-react';
import {
  createMigrationSource,
  deleteMigrationSource,
  discoverMigrationSourceRepositories,
  listMigrationDrivers,
  listMigrationJobs,
  listMigrationSources,
  listRepositories,
  preflightMigrationSource,
  provisionFromMigrationSource,
  resumeMigrationJob,
  startMigrationJob,
  testMigrationSource,
  verifyMigrationParity,
} from '../client/sdk.gen';
import type { MigrationPreflightResponse, VerifyMigrationResponse } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { FormatIcon } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { AppSelect } from '../components/ui/Select';
import { AppSwitch } from '../components/ui/Switch';
import { useToast } from '../components/ui/Toast';
import { formatBytes, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function MigrationsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [activeTab, setActiveTab] = useState<'sources' | 'jobs'>('sources');
  const [addDialogOpen, setAddDialogOpen] = useState(false);
  const [pendingDeleteSource, setPendingDeleteSource] = useState<{ id: string; name: string } | null>(null);
  const [pendingProvisionMode, setPendingProvisionMode] = useState<'hosted' | 'pull_through_proxy' | 'preserve_topology' | null>(null);
  const [provisionAnonRead, setProvisionAnonRead] = useState(false);
  const [name, setName] = useState('');
  const [driver, setDriver] = useState<'nexus3' | 'arka'>('nexus3');
  const [baseUrl, setBaseUrl] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');

  const [selectedSourceId, setSelectedSourceId] = useState('');
  const [targetByRemote, setTargetByRemote] = useState<Record<string, string>>({});
  const [testResults, setTestResults] = useState<Record<string, { ok: boolean; message: string }>>({});
  const [testingId, setTestingId] = useState('');
  const [verifyingRepo, setVerifyingRepo] = useState('');
  const [parityReport, setParityReport] = useState<VerifyMigrationResponse | null>(null);
  const [preflightSourceName, setPreflightSourceName] = useState('');
  const [preflightReport, setPreflightReport] = useState<MigrationPreflightResponse | null>(null);

  const driversQuery = useQuery({
    queryKey: ['migrations', 'drivers'],
    queryFn: async () => unwrap(await listMigrationDrivers()),
  });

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
          body: { name: name.trim(), driver, baseUrl: baseUrl.trim(), username: username.trim(), password },
        }),
      ),
    onSuccess: (created) => {
      setName('');
      setBaseUrl('');
      setUsername('');
      setPassword('');
      setAddDialogOpen(false);
      setSelectedSourceId(created.id);
      toast.success(t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['migrations', 'sources'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const testSrcMut = useMutation({
    mutationFn: async (id: string) => {
      setTestingId(id);
      return unwrap(await testMigrationSource({ path: { id } }));
    },
    onSuccess: (res, id) => {
      setTestResults((prev) => ({
        ...prev,
        [id]: { ok: res.ok, message: res.message || 'OK' },
      }));
      if (res.ok) {
        toast.success(res.message || 'OK');
      } else {
        toast.error(res.message || t('toast.errorTitle'));
      }
    },
    onError: (err, id) => {
      setTestResults((prev) => ({
        ...prev,
        [id]: { ok: false, message: err.message },
      }));
      toast.apiError(err);
    },
    onSettled: () => setTestingId(''),
  });

  const preflightMut = useMutation({
    mutationFn: async (args: { id: string; name: string }) => {
      setPreflightSourceName(args.name);
      return unwrap(await preflightMigrationSource({ path: { id: args.id } }));
    },
    onSuccess: (report) => {
      setPreflightReport(report);
      toast.info(t('mig.preflightTitle'));
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteSrcMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteMigrationSource({ path: { id } })),
    onSuccess: (_, id) => {
      setPendingDeleteSource(null);
      if (selectedSourceId === id) setSelectedSourceId('');
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['migrations', 'sources'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const provisionMut = useMutation({
    mutationFn: async (args: {
      mode: 'hosted' | 'pull_through_proxy' | 'preserve_topology';
      anonymousRead: boolean;
    }) =>
      unwrap(
        await provisionFromMigrationSource({
          path: { id: selectedSourceId },
          body: { mode: args.mode, anonymousRead: args.anonymousRead },
        }),
      ),
    onSuccess: () => {
      setPendingProvisionMode(null);
      setProvisionAnonRead(false);
      toast.success(t('toast.provisionDone'));
      void qc.invalidateQueries({ queryKey: ['repositories'] });
    },
    onError: (err) => toast.apiError(err),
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
    onSuccess: () => {
      toast.success(t('toast.migStarted'), {
        action: {
          label: t('toast.migViewJobs'),
          onClick: () => setActiveTab('jobs'),
        },
      });
      void qc.invalidateQueries({ queryKey: ['migrations', 'jobs'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const resumeJobMut = useMutation({
    mutationFn: async (jobId: string) => unwrap(await resumeMigrationJob({ path: { id: jobId } })),
    onSuccess: () => {
      toast.success(t('toast.jobRetried'));
      void qc.invalidateQueries({ queryKey: ['migrations', 'jobs'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const verifyParityMut = useMutation({
    mutationFn: async (args: { sourceRepoName: string; targetRepoId: string }) => {
      setVerifyingRepo(args.sourceRepoName);
      return unwrap(
        await verifyMigrationParity({
          path: { id: selectedSourceId },
          body: {
            sourceRepoName: args.sourceRepoName,
            targetRepoId: args.targetRepoId,
            shadowReadSample: 10,
            maxDiffItems: 50,
            allowExtraInArka: true,
          },
        }),
      );
    },
    onSuccess: (report) => {
      setParityReport(report);
      if (report.readyForCutover) {
        toast.success(t('mig.verifyReady'));
      } else {
        toast.error(t('mig.verifyNotReady'));
      }
    },
    onError: (err) => toast.apiError(err),
    onSettled: () => setVerifyingRepo(''),
  });

  const handleAddSource = (e: FormEvent) => {
    e.preventDefault();
    createSrcMut.mutate();
  };

  const sources = sourcesQuery.data?.items ?? [];
  const jobs = jobsQuery.data?.items ?? [];
  const hostedRepos = hostedReposQuery.data?.items ?? [];
  const drivers = driversQuery.data?.items ?? [
    { driver: 'nexus3', displayName: 'Sonatype Nexus Repository 3' },
    { driver: 'arka', displayName: 'Arka Remote Registry' },
  ];

  return (
    <div>
      {/* Header */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('mig.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('mig.subtitle')}
          </p>
        </div>

        <Dialog.Root open={addDialogOpen} onOpenChange={setAddDialogOpen}>
          <Dialog.Trigger asChild>
            <Button size="sm" variant="primary">
              <Plus className="h-3.5 w-3.5" />
              {t('mig.addBtn')}
            </Button>
          </Dialog.Trigger>
          <Dialog.Portal>
            <Dialog.Overlay className="fixed inset-0 z-40 bg-black/45" />
            <Dialog.Content className="lin-dialog fixed top-1/2 left-1/2 z-50 max-h-[88vh] w-full max-w-md -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-xl p-5">
              <div className="mb-4 flex items-center justify-between">
                <Dialog.Title className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {t('mig.addTitle')}
                </Dialog.Title>
                <Dialog.Close className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]" style={{ color: 'var(--text-muted)' }}>
                  <X className="h-4 w-4" />
                </Dialog.Close>
              </div>

              <form onSubmit={handleAddSource} className="space-y-3.5">
                <AppSelect
                  label={t('mig.fieldDriver')}
                  value={driver}
                  onValueChange={(v) => {
                    if (v === 'nexus3' || v === 'arka') setDriver(v);
                  }}
                  options={drivers.map((d) => ({ value: d.driver, label: d.displayName }))}
                />
                <TextInput
                  label={t('mig.fieldName')}
                  value={name}
                  onChange={setName}
                  required
                  placeholder="prod-source"
                />
                <TextInput
                  label={t('mig.fieldBaseUrl')}
                  type="url"
                  value={baseUrl}
                  onChange={setBaseUrl}
                  required
                  placeholder="https://registry.internal"
                  leftIcon={<Globe className="h-3.5 w-3.5" />}
                />
                <div className="grid grid-cols-2 gap-3">
                  <TextInput
                    label={t('mig.fieldUsername')}
                    value={username}
                    onChange={setUsername}
                    placeholder="admin"
                    leftIcon={<User className="h-3.5 w-3.5" />}
                  />
                  <TextInput
                    label={t('mig.fieldPassword')}
                    type="password"
                    value={password}
                    onChange={setPassword}
                    placeholder="••••••••"
                    leftIcon={<Lock className="h-3.5 w-3.5" />}
                  />
                </div>

                {createSrcMut.isError && (
                  <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
                    {createSrcMut.error.message}
                  </div>
                )}

                <div className="flex justify-end gap-2 pt-1">
                  <Dialog.Close asChild>
                    <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                  </Dialog.Close>
                  <Button type="submit" variant="primary" disabled={createSrcMut.isPending}>
                    {createSrcMut.isPending ? t('common.creating') : t('mig.addBtn')}
                  </Button>
                </div>
              </form>
            </Dialog.Content>
          </Dialog.Portal>
        </Dialog.Root>
      </div>

      {/* Clean 2-tab workspace */}
      <Tabs.Root value={activeTab} onValueChange={(v) => { if (v === 'sources' || v === 'jobs') setActiveTab(v); }}>
        <Tabs.List
          className="flex gap-1 border-b px-6"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <MigTab value="sources">
            {t('mig.tabSources')} ({sources.length})
          </MigTab>
          <MigTab value="jobs">
            {t('mig.tabJobs')} ({jobs.length})
          </MigTab>
        </Tabs.List>

        {/* Tab 1: Sources & Discovery */}
        <Tabs.Content value="sources" className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          <section style={{ borderColor: 'var(--border-subtle)' }}>
            <div
              className="border-b px-6 py-2 text-xs font-medium"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-secondary)',
              }}
            >
              {t('mig.sourcesTitle')} ({sources.length})
            </div>
            {sources.length === 0 ? (
              <div className="px-6 py-12 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('mig.noSources')}
              </div>
            ) : (
              <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {sources.map((src) => {
                  const selected = selectedSourceId === src.id;
                  const testRes = testResults[src.id];
                  return (
                    <div
                      key={src.id}
                      className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3"
                      style={{
                        borderColor: 'var(--border-subtle)',
                        backgroundColor: selected ? 'var(--bg-active)' : undefined,
                      }}
                    >
                      <div className="flex min-w-0 flex-wrap items-center gap-2.5">
                        <span className="text-[13px] font-medium" style={{ color: 'var(--text-primary)' }}>
                          {src.name}
                        </span>
                        <span
                          className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
                          style={{
                            borderColor: 'var(--border-subtle)',
                            backgroundColor: 'var(--bg-subtle)',
                            color: 'var(--text-secondary)',
                          }}
                        >
                          {src.driver}
                        </span>
                        <span className="inline-flex items-center gap-1 font-mono text-xs" style={{ color: 'var(--text-muted)' }}>
                          <span className="truncate">{src.baseUrl}</span>
                          <CopyButton value={src.baseUrl} />
                        </span>
                        {testRes && (
                          <span
                            className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] font-medium ${
                              testRes.ok
                                ? 'border-emerald-500/35 bg-emerald-500/12 text-emerald-600 dark:text-emerald-400'
                                : 'border-rose-500/35 bg-rose-500/12 text-rose-600 dark:text-rose-400'
                            }`}
                          >
                            {testRes.ok ? 'OK' : testRes.message}
                          </span>
                        )}
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <Button
                          size="sm"
                          variant="secondary"
                          disabled={testingId === src.id}
                          onClick={() => testSrcMut.mutate(src.id)}
                        >
                          <PlugZap className="h-3 w-3" /> {t('mig.test')}
                        </Button>
                        <Button
                          size="sm"
                          variant="secondary"
                          disabled={preflightMut.isPending}
                          onClick={() => preflightMut.mutate({ id: src.id, name: src.name })}
                        >
                          <Activity className="h-3 w-3" /> {t('mig.preflight')}
                        </Button>
                        <Button
                          size="sm"
                          variant={selected ? 'secondary' : 'primary'}
                          onClick={() => setSelectedSourceId(src.id)}
                        >
                          {t('mig.discover')}
                        </Button>
                        <button
                          type="button"
                          onClick={() => setPendingDeleteSource({ id: src.id, name: src.name })}
                          className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                          style={{ color: 'var(--text-muted)' }}
                          title={t('common.delete')}
                          aria-label={t('common.delete')}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}

            {preflightReport && (
              <div
                className="border-t"
                style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
              >
                <div
                  className="flex flex-wrap items-center justify-between gap-2 border-b px-6 py-2.5 text-xs"
                  style={{ borderColor: 'var(--border-subtle)' }}
                >
                  <div className="flex flex-wrap items-center gap-2.5">
                    <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {t('mig.preflightTitle')} · {preflightSourceName}
                    </span>
                    <span
                      className={`inline-flex items-center gap-1.5 rounded border px-1.5 py-0.5 text-[11px] font-medium ${
                        preflightReport.reachable
                          ? 'border-emerald-500/35 bg-emerald-500/12 text-emerald-600 dark:text-emerald-400'
                          : 'border-rose-500/35 bg-rose-500/12 text-rose-600 dark:text-rose-400'
                      }`}
                    >
                      {preflightReport.reachable ? 'OK' : 'Unreachable'}
                    </span>
                    {(preflightReport.server || preflightReport.version) && (
                      <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        {[preflightReport.server, preflightReport.version].filter(Boolean).join(' · ')}
                      </span>
                    )}
                  </div>
                  <button
                    type="button"
                    onClick={() => setPreflightReport(null)}
                    className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
                <div
                  className="grid grid-cols-2 divide-y sm:grid-cols-5 sm:divide-x sm:divide-y-0"
                  style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
                >
                  <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                    <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>Hosted / Proxy / Group</div>
                    <div className="tabular-nums mt-0.5 text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {preflightReport.hostedCount} / {preflightReport.proxyCount} / {preflightReport.groupCount}
                    </div>
                  </div>
                  <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                    <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.preflightSupported')}</div>
                    <div className="tabular-nums mt-0.5 text-sm font-semibold text-emerald-600 dark:text-emerald-400">
                      {preflightReport.supportedCount}
                    </div>
                  </div>
                  <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                    <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.preflightUnsupported')}</div>
                    <div className="tabular-nums mt-0.5 text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {preflightReport.unsupportedCount}
                    </div>
                  </div>
                  <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                    <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.preflightTopologyApi')}</div>
                    <div className="mt-0.5 text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                      {preflightReport.repositorySettingsReadable ? t('common.enabled') : t('common.disabled')}
                    </div>
                  </div>
                  <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                    <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.preflightSecurityApi')}</div>
                    <div className="mt-0.5 text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                      {preflightReport.securityApiReadable ? t('common.enabled') : t('common.disabled')}
                    </div>
                  </div>
                </div>
                {(preflightReport.warnings ?? []).length > 0 && (
                  <div className="border-t px-6 py-2.5 text-xs text-amber-700 dark:text-amber-400" style={{ borderColor: 'var(--border-subtle)' }}>
                    {(preflightReport.warnings ?? []).join(' · ')}
                  </div>
                )}
              </div>
            )}
          </section>

          {/* Discovered repositories */}
          {selectedSourceId && (
            <section style={{ borderColor: 'var(--border-subtle)' }}>
              <div
                className="flex flex-wrap items-center justify-between gap-2 border-b px-6 py-2.5"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                }}
              >
                <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                  {t('mig.discoveredTitle')} ({discoveryQuery.data?.items?.length ?? 0})
                </span>
                <div className="flex flex-wrap items-center gap-1.5">
                  <Button
                    size="sm"
                    variant="primary"
                    disabled={provisionMut.isPending}
                    onClick={() => {
                      setProvisionAnonRead(false);
                      setPendingProvisionMode('hosted');
                    }}
                  >
                    {t('mig.provisionHosted')}
                  </Button>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={provisionMut.isPending}
                    onClick={() => {
                      setProvisionAnonRead(false);
                      setPendingProvisionMode('pull_through_proxy');
                    }}
                  >
                    {t('mig.provisionProxy')}
                  </Button>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={provisionMut.isPending}
                    onClick={() => {
                      setProvisionAnonRead(false);
                      setPendingProvisionMode('preserve_topology');
                    }}
                  >
                    {t('mig.provisionTopology')}
                  </Button>
                  <Button size="sm" variant="ghost" onClick={() => void discoveryQuery.refetch()}>
                    <RefreshCw className={`h-3.5 w-3.5 ${discoveryQuery.isFetching ? 'animate-spin' : ''}`} />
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

              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead
                    className="border-b text-[11px] font-medium uppercase tracking-wider"
                    style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
                  >
                    <tr>
                      <th className="px-6 py-2.5">{t('mig.colSourceRepo')}</th>
                      <th className="px-4 py-2.5">{t('mig.colFormatMap')}</th>
                      <th className="px-4 py-2.5">{t('mig.colTargetRepo')}</th>
                      <th className="px-6 py-2.5 text-right">{t('repos.colActions')}</th>
                    </tr>
                  </thead>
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
                          <td className="whitespace-nowrap px-6 py-2.5 text-right">
                            {remote.supported && chosenTarget && (
                              <div className="inline-flex items-center gap-1.5">
                                <Button
                                  size="sm"
                                  variant="secondary"
                                  disabled={verifyingRepo === remote.name}
                                  onClick={() =>
                                    verifyParityMut.mutate({
                                      sourceRepoName: remote.name,
                                      targetRepoId: chosenTarget,
                                    })
                                  }
                                >
                                  <ShieldCheck className="h-3 w-3" />
                                  {verifyingRepo === remote.name ? t('mig.verifying') : t('mig.verify')}
                                </Button>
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
                              </div>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>

              {verifyParityMut.isError && (
                <div className="border-t px-6 py-3 text-xs text-rose-600 dark:text-rose-400" style={{ borderColor: 'var(--border-subtle)' }}>
                  {verifyParityMut.error.message}
                </div>
              )}

              {parityReport && (
                <div
                  className="border-t"
                  style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
                >
                  <div
                    className="flex flex-wrap items-center justify-between gap-2 border-b px-6 py-2.5 text-xs"
                    style={{ borderColor: 'var(--border-subtle)' }}
                  >
                    <div className="flex flex-wrap items-center gap-2.5">
                      <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {t('mig.verifyTitle')}
                      </span>
                      <span
                        className={`inline-flex items-center gap-1.5 rounded border px-1.5 py-0.5 text-[11px] font-medium ${
                          parityReport.readyForCutover
                            ? 'border-emerald-500/35 bg-emerald-500/12 text-emerald-600 dark:text-emerald-400'
                            : 'border-rose-500/35 bg-rose-500/12 text-rose-600 dark:text-rose-400'
                        }`}
                      >
                        <span
                          className="h-1.5 w-1.5 rounded-full"
                          style={{ backgroundColor: parityReport.readyForCutover ? '#10b981' : '#f43f5e' }}
                        />
                        {parityReport.readyForCutover ? t('mig.verifyReady') : t('mig.verifyNotReady')}
                      </span>
                      <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        {parityReport.sourceRepoName} → {parityReport.targetRepoName} · {parityReport.durationMs} ms
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => setParityReport(null)}
                      className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
                      style={{ color: 'var(--text-muted)' }}
                    >
                      <X className="h-3.5 w-3.5" />
                    </button>
                  </div>

                  <div
                    className="grid grid-cols-2 divide-y sm:grid-cols-5 sm:divide-x sm:divide-y-0"
                    style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
                  >
                    <div className="px-6 py-3" style={{ borderColor: 'var(--border-subtle)' }}>
                      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.verifyRemote')}</div>
                      <div className="tabular-nums mt-0.5 text-base font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {parityReport.totalRemote}
                      </div>
                    </div>
                    <div className="px-6 py-3" style={{ borderColor: 'var(--border-subtle)' }}>
                      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.verifyMatched')}</div>
                      <div className="tabular-nums mt-0.5 text-base font-semibold text-emerald-600 dark:text-emerald-400">
                        {parityReport.matched}
                      </div>
                    </div>
                    <div className="px-6 py-3" style={{ borderColor: 'var(--border-subtle)' }}>
                      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.verifyMissing')}</div>
                      <div
                        className={`tabular-nums mt-0.5 text-base font-semibold ${
                          parityReport.missingCount > 0 ? 'text-rose-600 dark:text-rose-400' : ''
                        }`}
                        style={parityReport.missingCount === 0 ? { color: 'var(--text-primary)' } : undefined}
                      >
                        {parityReport.missingCount}
                      </div>
                    </div>
                    <div className="px-6 py-3" style={{ borderColor: 'var(--border-subtle)' }}>
                      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.verifyMismatch')}</div>
                      <div
                        className={`tabular-nums mt-0.5 text-base font-semibold ${
                          parityReport.checksumMismatchCount > 0 ? 'text-rose-600 dark:text-rose-400' : ''
                        }`}
                        style={parityReport.checksumMismatchCount === 0 ? { color: 'var(--text-primary)' } : undefined}
                      >
                        {parityReport.checksumMismatchCount}
                      </div>
                    </div>
                    <div className="px-6 py-3" style={{ borderColor: 'var(--border-subtle)' }}>
                      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.verifyShadow')}</div>
                      <div className="tabular-nums mt-0.5 text-base font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {parityReport.shadowReadPassed} / {parityReport.shadowReadChecked}
                      </div>
                    </div>
                  </div>
                </div>
              )}
            </section>
          )}
        </Tabs.Content>

        {/* Tab 2: Migration Jobs History */}
        <Tabs.Content value="jobs">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead
                className="border-b text-[11px] font-medium uppercase tracking-wider"
                style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
              >
                <tr>
                  <th className="px-6 py-2.5">{t('mig.colSourceRepo')}</th>
                  <th className="px-4 py-2.5">{t('mig.colStatus')}</th>
                  <th className="px-4 py-2.5">{t('mig.colProgress')}</th>
                  <th className="px-4 py-2.5">{t('mig.colTransferred')}</th>
                  <th className="px-4 py-2.5">{t('mig.colStarted')}</th>
                  <th className="px-6 py-2.5 text-right">{t('repos.colActions')}</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {jobs.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="px-6 py-12 text-center" style={{ color: 'var(--text-muted)' }}>
                      {t('mig.noJobs')}
                    </td>
                  </tr>
                ) : (
                  jobs.map((j) => {
                    const dot =
                      j.status === 'completed'
                        ? '#10b981'
                        : j.status === 'running'
                          ? '#f59e0b'
                          : j.status === 'failed'
                            ? '#f43f5e'
                            : '#71717a';
                    return (
                      <tr key={j.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                        <td className="px-6 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                          {j.sourceRepoName}
                        </td>
                        <td className="px-4 py-2.5">
                          <span className="inline-flex items-center gap-1.5 capitalize" style={{ color: 'var(--text-primary)' }}>
                            <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: dot }} />
                            {j.status}
                          </span>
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
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        </Tabs.Content>
      </Tabs.Root>

      <ConfirmDialog
        open={Boolean(pendingDeleteSource)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteSource(null);
        }}
        title={t('confirm.deleteSourceTitle')}
        description={t('confirm.deleteSourceDesc')}
        targetName={pendingDeleteSource?.name}
        confirmLabel={t('common.delete')}
        loading={deleteSrcMut.isPending}
        onConfirm={() => {
          if (pendingDeleteSource) deleteSrcMut.mutate(pendingDeleteSource.id);
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingProvisionMode)}
        onOpenChange={(open) => {
          if (!open) {
            setPendingProvisionMode(null);
            setProvisionAnonRead(false);
          }
        }}
        title={t('confirm.provisionTitle')}
        description={t('confirm.provisionDesc', {
          mode:
            pendingProvisionMode === 'hosted'
              ? t('mig.provisionHosted')
              : pendingProvisionMode === 'pull_through_proxy'
                ? t('mig.provisionProxy')
                : t('mig.provisionTopology'),
        })}
        variant="primary"
        confirmLabel={t('common.confirm')}
        loading={provisionMut.isPending}
        onConfirm={() => {
          if (pendingProvisionMode) {
            provisionMut.mutate({
              mode: pendingProvisionMode,
              anonymousRead: provisionAnonRead,
            });
          }
        }}
      >
        <div
          className="rounded-md border px-3 py-2.5"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <AppSwitch
            checked={provisionAnonRead}
            onCheckedChange={setProvisionAnonRead}
            label={t('confirm.provisionAnonLabel')}
            description={t('confirm.provisionAnonHint')}
          />
        </div>
      </ConfirmDialog>
    </div>
  );
}

function MigTab({ value, children }: { value: string; children: React.ReactNode }) {
  return (
    <Tabs.Trigger
      value={value}
      className="cursor-pointer border-b-2 border-transparent px-3 py-2.5 text-xs font-medium text-[var(--text-muted)] transition-colors hover:text-[var(--text-primary)] data-[state=active]:border-[var(--accent)] data-[state=active]:text-[var(--text-primary)]"
    >
      {children}
    </Tabs.Trigger>
  );
}
