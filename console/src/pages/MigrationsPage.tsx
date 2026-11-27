import { useState, type FormEvent } from 'react';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  ArrowLeftRight,
  CheckCircle2,
  Globe,
  KeyRound,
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
import type { MigrationJob, MigrationPreflightResponse, VerifyMigrationResponse } from '../client/types.gen';
import { AppTabsList, AppTabTrigger } from '../components/ui/AppTabs';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { CredentialStatusBadge } from '../components/ui/CredentialStatusBadge';
import { EmptyState } from '../components/ui/EmptyState';
import { FormatIcon } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { AppSelect } from '../components/ui/Select';
import { StatusBadge, type StatusTone } from '../components/ui/StatusBadge';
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
  const [bearerToken, setBearerToken] = useState('');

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
    refetchInterval: (q) => {
      const items = q.state.data?.items ?? [];
      return items.some((j) => j.status === 'running' || j.status === 'pending') ? 4000 : false;
    },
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
          body: {
            name: name.trim(),
            driver,
            baseUrl: baseUrl.trim(),
            username: username.trim() || undefined,
            password: password || undefined,
            bearerToken: bearerToken || undefined,
          },
        }),
      ),
    onSuccess: (created) => {
      setName('');
      setBaseUrl('');
      setUsername('');
      setPassword('');
      setBearerToken('');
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

  const activeStep = parityReport
    ? 4
    : jobs.length > 0 || Boolean(provisionMut.data)
      ? 3
      : Boolean(selectedSourceId || preflightReport)
        ? 2
        : sources.length > 0
          ? 2
          : 1;

  const jobStatusMeta = (status: MigrationJob['status']): { tone: StatusTone; label: string } => {
    switch (status) {
      case 'completed':
        return { tone: 'success', label: t('mig.status.completed') };
      case 'running':
        return { tone: 'warning', label: t('mig.status.running') };
      case 'pending':
        return { tone: 'info', label: t('mig.status.pending') };
      case 'failed':
        return { tone: 'danger', label: t('mig.status.failed') };
      case 'canceled':
      default:
        return { tone: 'neutral', label: t('mig.status.canceled') };
    }
  };

  return (
    <div>
      {/* Header */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1
            className="text-[19px] font-semibold tracking-[-0.02em]"
            style={{ color: 'var(--text-primary)' }}
          >
            {t('mig.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('mig.subtitle')}
          </p>
        </div>

        <Button size="sm" variant="primary" onClick={() => setAddDialogOpen(true)}>
          <Plus className="h-3.5 w-3.5" />
          {t('mig.addBtn')}
        </Button>
      </div>

      {/* 4-Step Migration Workflow Stepper */}
      <div
        className="grid grid-cols-2 gap-2 border-b px-6 py-3 lg:grid-cols-4"
        style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
      >
        {(
          [
            { step: 1, label: t('mig.step1') },
            { step: 2, label: t('mig.step2') },
            { step: 3, label: t('mig.step3') },
            { step: 4, label: t('mig.step4') },
          ] as const
        ).map((item) => {
          const done = item.step < activeStep;
          const current = item.step === activeStep;
          return (
            <div
              key={item.step}
              className="flex items-center gap-2 rounded-md border px-3 py-2 text-xs font-medium"
              style={{
                backgroundColor: current ? 'var(--bg-surface)' : 'transparent',
                borderColor: current ? 'var(--accent)' : 'var(--border-subtle)',
                color: current
                  ? 'var(--text-primary)'
                  : done
                    ? 'var(--status-success-text)'
                    : 'var(--text-muted)',
              }}
            >
              {done ? (
                <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
              ) : (
                <span
                  className="flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-[10px] font-semibold"
                  style={{
                    backgroundColor: current ? 'var(--accent-soft)' : 'var(--bg-active)',
                    color: current ? 'var(--accent-text)' : 'var(--text-muted)',
                  }}
                >
                  {item.step}
                </span>
              )}
              <span className="truncate">{item.label}</span>
            </div>
          );
        })}
      </div>

      {/* Add Source Modal */}
      <Modal open={addDialogOpen} onOpenChange={setAddDialogOpen} title={t('mig.addTitle')} size="md">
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
          <TextInput
            label={t('mig.fieldBearerToken')}
            type="password"
            value={bearerToken}
            onChange={setBearerToken}
            placeholder={t('mig.fieldBearerTokenPlaceholder')}
            leftIcon={<KeyRound className="h-3.5 w-3.5" />}
          />

          {createSrcMut.isError && (
            <div
              className="rounded-md border px-2.5 py-2 text-xs"
              style={{
                backgroundColor: 'var(--status-danger-bg)',
                borderColor: 'var(--status-danger-border)',
                color: 'var(--status-danger-text)',
              }}
            >
              {createSrcMut.error.message}
            </div>
          )}

          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setAddDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={createSrcMut.isPending}>
              {createSrcMut.isPending ? t('common.creating') : t('mig.addBtn')}
            </Button>
          </div>
        </form>
      </Modal>

      {/* Clean 2-tab workspace */}
      <Tabs.Root value={activeTab} onValueChange={(v) => { if (v === 'sources' || v === 'jobs') setActiveTab(v); }}>
        <AppTabsList>
          <AppTabTrigger value="sources">
            {t('mig.tabSources')} ({sources.length})
          </AppTabTrigger>
          <AppTabTrigger value="jobs">
            {t('mig.tabJobs')} ({jobs.length})
          </AppTabTrigger>
        </AppTabsList>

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
              <EmptyState
                icon={<ArrowLeftRight className="h-4 w-4" />}
                title={t('mig.noSources')}
                action={
                  <Button size="sm" variant="primary" onClick={() => setAddDialogOpen(true)}>
                    <Plus className="h-3.5 w-3.5" />
                    {t('mig.addBtn')}
                  </Button>
                }
              />
            ) : (
              <div className="max-w-5xl divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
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
                        {src.hasPassword && (
                          <CredentialStatusBadge
                            configured
                            label={t('cred.passwordEncrypted')}
                            size="xs"
                          />
                        )}
                        {src.hasBearerToken && (
                          <CredentialStatusBadge
                            configured
                            label={t('cred.bearerTokenEncrypted')}
                            size="xs"
                          />
                        )}
                        {!src.hasPassword && !src.hasBearerToken && (
                          <CredentialStatusBadge
                            configured={false}
                            unconfiguredLabel={t('cred.noAuthConfigured')}
                            size="xs"
                          />
                        )}
                        {testRes && (
                          <StatusBadge tone={testRes.ok ? 'success' : 'danger'}>
                            {testRes.ok ? t('mig.reachable') : testRes.message}
                          </StatusBadge>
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
                          className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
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
                    <StatusBadge tone={preflightReport.reachable ? 'success' : 'danger'}>
                      {preflightReport.reachable ? t('mig.reachable') : t('mig.unreachable')}
                    </StatusBadge>
                    {(preflightReport.server || preflightReport.version) && (
                      <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        {[preflightReport.server, preflightReport.version].filter(Boolean).join(' · ')}
                      </span>
                    )}
                  </div>
                  <button
                    type="button"
                    onClick={() => setPreflightReport(null)}
                    aria-label={t('common.close')}
                    title={t('common.close')}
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
                    <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {t('mig.topologyCounts')}
                    </div>
                    <div className="tabular-nums mt-0.5 text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {preflightReport.hostedCount} / {preflightReport.proxyCount} / {preflightReport.groupCount}
                    </div>
                  </div>
                  <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                    <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.preflightSupported')}</div>
                    <div className="tabular-nums mt-0.5 text-sm font-semibold" style={{ color: 'var(--status-success-text)' }}>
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
                  <div
                    className="border-t px-6 py-2.5 text-xs"
                    style={{ borderColor: 'var(--border-subtle)', color: 'var(--status-warning-text)' }}
                  >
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
                  {t('mig.provisionSummary', {
                    mode: provisionMut.data.mode,
                    created: provisionMut.data.created,
                    skipped: provisionMut.data.skipped,
                    unsupported: provisionMut.data.unsupported,
                  })}
                </div>
              )}

              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead
                    className="border-b text-[11px] font-medium uppercase tracking-wider"
                    style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
                  >
                    <tr>
                      <th className="whitespace-nowrap px-6 py-2.5">{t('mig.colSourceRepo')}</th>
                      <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colFormatMap')}</th>
                      <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colTargetRepo')}</th>
                      <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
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
                <div
                  className="border-t px-6 py-3 text-xs"
                  style={{ borderColor: 'var(--border-subtle)', color: 'var(--status-danger-text)' }}
                >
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
                      <StatusBadge tone={parityReport.readyForCutover ? 'success' : 'danger'}>
                        {parityReport.readyForCutover ? t('mig.verifyReady') : t('mig.verifyNotReady')}
                      </StatusBadge>
                      <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        {parityReport.sourceRepoName} → {parityReport.targetRepoName} · {parityReport.durationMs} ms
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => setParityReport(null)}
                      aria-label={t('common.close')}
                      title={t('common.close')}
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
                      <div className="tabular-nums mt-0.5 text-base font-semibold" style={{ color: 'var(--status-success-text)' }}>
                        {parityReport.matched}
                      </div>
                    </div>
                    <div className="px-6 py-3" style={{ borderColor: 'var(--border-subtle)' }}>
                      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.verifyMissing')}</div>
                      <div
                        className="tabular-nums mt-0.5 text-base font-semibold"
                        style={{
                          color: parityReport.missingCount > 0 ? 'var(--status-danger-text)' : 'var(--text-primary)',
                        }}
                      >
                        {parityReport.missingCount}
                      </div>
                    </div>
                    <div className="px-6 py-3" style={{ borderColor: 'var(--border-subtle)' }}>
                      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.verifyMismatch')}</div>
                      <div
                        className="tabular-nums mt-0.5 text-base font-semibold"
                        style={{
                          color:
                            parityReport.checksumMismatchCount > 0
                              ? 'var(--status-danger-text)'
                              : 'var(--text-primary)',
                        }}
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
                  <th className="whitespace-nowrap px-6 py-2.5">{t('mig.colSourceRepo')}</th>
                  <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colStatus')}</th>
                  <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colProgress')}</th>
                  <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colTransferred')}</th>
                  <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colStarted')}</th>
                  <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {jobs.length === 0 ? (
                  <tr>
                    <td colSpan={6}>
                      <EmptyState icon={<ArrowLeftRight className="h-4 w-4" />} title={t('mig.noJobs')} />
                    </td>
                  </tr>
                ) : (
                  jobs.map((j) => {
                    const meta = jobStatusMeta(j.status);
                    const processed = j.importedCount + j.skippedCount + j.failedCount;
                    const pct =
                      j.totalDiscovered > 0
                        ? Math.min(100, Math.round((processed / j.totalDiscovered) * 100))
                        : j.status === 'completed'
                          ? 100
                          : 0;
                    return (
                      <tr key={j.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                        <td className="px-6 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                          {j.sourceRepoName}
                        </td>
                        <td className="whitespace-nowrap px-4 py-2.5">
                          <StatusBadge tone={meta.tone} variant="dot" pulse={j.status === 'running'}>
                            {meta.label}
                          </StatusBadge>
                        </td>
                        <td className="min-w-[210px] px-4 py-2.5">
                          <div className="space-y-1">
                            <div
                              className="h-1.5 w-full max-w-[220px] overflow-hidden rounded-full"
                              style={{ backgroundColor: 'var(--bg-active)' }}
                            >
                              <div
                                className="h-full rounded-full transition-all"
                                style={{
                                  width: `${pct}%`,
                                  backgroundColor:
                                    j.failedCount > 0
                                      ? 'var(--status-danger-base)'
                                      : j.status === 'completed'
                                        ? 'var(--status-success-base)'
                                        : 'var(--accent)',
                                }}
                              />
                            </div>
                            <div className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              {t('mig.progressDetail', {
                                imported: j.importedCount,
                                skipped: j.skippedCount,
                                failed: j.failedCount,
                                total: j.totalDiscovered,
                              })}
                            </div>
                          </div>
                        </td>
                        <td className="tabular-nums whitespace-nowrap px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                          {formatBytes(j.bytesTransferred)}
                        </td>
                        <td className="tabular-nums whitespace-nowrap px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                          {formatDate(j.startedAt)}
                        </td>
                        <td className="whitespace-nowrap px-6 py-2.5 text-right">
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
