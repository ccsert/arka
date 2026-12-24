import { ErrorState } from '../components/ui/ErrorState';
import { useEffect, useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { CheckCircle2, Play, Plus } from 'lucide-react';
import {
  getMigrationJob,
  listMigrationDrivers,
  listMigrationJobs,
  listMigrationSources,
  listRepositories,
} from '../client/sdk.gen';
import type { MigrationJob } from '../client/types.gen';
import { type WorkbenchView } from '../components/MigrationCutoverWorkbench';
import { AppTabsList, AppTabTrigger } from '../components/ui/AppTabs';
import { Button } from '../components/ui/Button';
import { ForbiddenState } from '../components/ui/ErrorState';
import { PageHeader } from '../components/ui/PageHeader';
import { ListSkeleton } from '../components/ui/TableSkeleton';
import { useToast } from '../components/ui/Toast';
import { unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import { isPlatformAdmin } from '../lib/m2Payloads';
import { isMigrationJobTerminal } from '../lib/m3Payloads';

import { MigrationDiscovery, useMigrationDiscovery } from './migrations/MigrationDiscovery';
import { MigrationJobsTab } from './migrations/MigrationJobsTab';
import { MigrationSourceDialog } from './migrations/MigrationSourceDialog';
import { MigrationSourcesTab, useMigrationSources } from './migrations/MigrationSourcesTab';
import { StartMigrationJobDialog, useStartMigrationJob } from './migrations/StartMigrationJobDialog';

export function MigrationsPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const toast = useToast();
  const qc = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();

  const isAdmin = isPlatformAdmin(principal);
  const urlJobId = searchParams.get('job') ?? '';
  const urlTab = searchParams.get('tab');
  const urlView = searchParams.get('view') === 'reconciliation' ? 'reconciliation' : 'readiness';
  const urlSourceWide = searchParams.get('sourceWide') === 'true';

  const [activeTab, setActiveTab] = useState<'sources' | 'jobs'>(() =>
    urlJobId || urlTab === 'jobs' ? 'jobs' : 'sources',
  );
  const [selectedJobId, setSelectedJobId] = useState<string>(urlJobId);
  const [pollingJobId, setPollingJobId] = useState<string>('');
  const [workbenchView, setWorkbenchView] = useState<WorkbenchView>(urlView);
  const [workbenchSourceWide, setWorkbenchSourceWide] = useState<boolean>(urlSourceWide);

  const [addDialogOpen, setAddDialogOpen] = useState(false);
  const driversQuery = useQuery({
    queryKey: ['migrations', 'drivers'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listMigrationDrivers()),
  });

  const sourcesQuery = useQuery({
    queryKey: ['migrations', 'sources'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listMigrationSources()),
  });

  const jobsQuery = useQuery({
    queryKey: ['migrations', 'jobs'],
    enabled: isAdmin,
    refetchInterval: (q) => {
      const items = q.state.data?.items ?? [];
      return items.some((j) => j.status === 'running' || j.status === 'pending') ? 4000 : false;
    },
    queryFn: async () => unwrap(await listMigrationJobs()),
  });

  const hostedReposQuery = useQuery({
    queryKey: ['repositories', 'hosted'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listRepositories({ query: { type: 'hosted' } })),
  });

  const pollJobQuery = useQuery({
    queryKey: ['migrations', 'job-poll', pollingJobId],
    enabled: isAdmin && Boolean(pollingJobId),
    refetchInterval: (q) => {
      const status = q.state.data?.status;
      return status && isMigrationJobTerminal(status) ? false : 2000;
    },
    queryFn: async () => unwrap(await getMigrationJob({ path: { id: pollingJobId } })),
  });

  useEffect(() => {
    const polled = pollJobQuery.data;
    if (!pollingJobId || !polled || polled.id !== pollingJobId) return;
    if (!isMigrationJobTerminal(polled.status)) return;

    setPollingJobId('');
    void qc.invalidateQueries({ queryKey: ['migrations', 'jobs'] });
    void qc.invalidateQueries({ queryKey: ['migrations', 'reconciliation'] });
    void qc.invalidateQueries({ queryKey: ['migrations', 'cutover-readiness'] });
    void qc.invalidateQueries({ queryKey: ['repository', polled.targetRepoId] });
    void qc.invalidateQueries({ queryKey: ['repositories'] });

    if (polled.status === 'failed') {
      toast.error(t('mig.jobCompletedToast', { status: polled.status }), {
        description: polled.lastError || undefined,
      });
    } else if (polled.status === 'completed' && polled.failedCount > 0) {
      toast.error(t('mig.jobPartial', { count: polled.failedCount }));
    } else if (polled.status === 'completed') {
      toast.success(t('mig.jobCompletedToast', { status: polled.status }));
    }
  }, [pollJobQuery.data, pollingJobId, qc, toast, t]);

  const selectJobForWorkbench = (jobId: string, switchTab = false) => {
    setSelectedJobId(jobId);
    if (switchTab) setActiveTab('jobs');
    const next = new URLSearchParams(searchParams);
    if (jobId) {
      next.set('job', jobId);
      next.set('tab', 'jobs');
    } else {
      next.delete('job');
    }
    setSearchParams(next, { replace: true });
  };

  const handleJobAccepted = (accepted: MigrationJob) => {
    selectJobForWorkbench(accepted.id, true);
    if (!isMigrationJobTerminal(accepted.status)) {
      setPollingJobId(accepted.id);
    }
    void qc.invalidateQueries({ queryKey: ['migrations', 'jobs'] });
  };

  const sources = sourcesQuery.data?.items ?? [];
  const jobs = jobsQuery.data?.items ?? [];
  const hostedRepos = hostedReposQuery.data?.items ?? [];
  const drivers = driversQuery.data?.items ?? [
    { driver: 'nexus3', displayName: 'Sonatype Nexus Repository 3' },
    { driver: 'arka', displayName: 'Arka Remote Registry' },
  ];

  useEffect(() => {
    const firstJob = jobs[0];
    if (!selectedJobId && firstJob && activeTab === 'jobs') {
      setSelectedJobId(firstJob.id);
    }
  }, [selectedJobId, jobs, activeTab]);

  const selectedJob = useMemo(() => {
    if (!selectedJobId) return null;
    if (pollJobQuery.data && pollJobQuery.data.id === selectedJobId) {
      return pollJobQuery.data;
    }
    return jobs.find((j) => j.id === selectedJobId) ?? null;
  }, [selectedJobId, jobs, pollJobQuery.data]);

  const sourceModel = useMigrationSources();
  const { selectedSourceId, setSelectedSourceId } = sourceModel;
  const discovery = useMigrationDiscovery(selectedSourceId, isAdmin);
  const startJob = useStartMigrationJob({
    selectedSourceId, sources, hostedRepos, isAdmin, handleJobAccepted, selectJobForWorkbench,
  });
  const { openStartJobModal } = startJob;

  if (!isAdmin) {
    return <ForbiddenState />;
  }

  const activeStep = discovery.parityReport
    ? 4
    : jobs.some((job) => job.sourceId === selectedSourceId) || Boolean(discovery.provisionMut.data)
      ? 3
      : Boolean(selectedSourceId || sourceModel.preflightReport)
        ? 2
        : sources.length > 0
          ? 2
          : 1;

  return (
    <div>
      <PageHeader
        title={t('mig.title')}
        subtitle={t('mig.subtitle')}
        actions={
          <>
            {sources.length > 0 && <Button
              size="sm"
              variant="secondary"
              disabled={hostedRepos.length === 0}
              onClick={() => openStartJobModal()}
            >
              <Play className="h-3.5 w-3.5" />
              {t('mig.newJobBtn')}
            </Button>}
            {(sources.length > 0 || sourcesQuery.isError || activeTab === 'jobs') && <Button size="sm" variant="primary" onClick={() => setAddDialogOpen(true)}>
              <Plus className="h-3.5 w-3.5" />
              {t('mig.addBtn')}
            </Button>}
          </>
        }
      />

      {/* 4-Step Migration Workflow Stepper (hidden on active jobs view for maximum table + workbench room) */}
      {(activeTab === 'sources' || jobs.length === 0) && (
      <div
        className="grid grid-cols-2 gap-2 border-b px-4 py-3 md:px-6 lg:grid-cols-4"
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
      )}

      <MigrationSourceDialog
        addDialogOpen={addDialogOpen}
        setAddDialogOpen={setAddDialogOpen}
        drivers={drivers}
        onSourceCreated={setSelectedSourceId}
      />
      <StartMigrationJobDialog sources={sources} hostedRepos={hostedRepos} model={startJob} />

      {/* Clean 2-tab workspace */}
      <Tabs.Root
        value={activeTab}
        onValueChange={(v) => {
          if (v === 'sources' || v === 'jobs') {
            setActiveTab(v);
            const next = new URLSearchParams(searchParams);
            if (v === 'sources') {
              next.delete('tab');
            } else {
              next.set('tab', 'jobs');
            }
            setSearchParams(next, { replace: true });
          }
        }}
      >
        <AppTabsList>
          <AppTabTrigger value="sources">
            {t('mig.tabSources')}{sourcesQuery.isSuccess ? ' (' + sources.length + ')' : ''}
          </AppTabTrigger>
          <AppTabTrigger value="jobs">
            {t('mig.tabJobs')}{jobsQuery.isSuccess ? ' (' + jobs.length + ')' : ''}
          </AppTabTrigger>
        </AppTabsList>

        {sourcesQuery.isError || sourcesQuery.isPending ? (
          <Tabs.Content value="sources">
            {sourcesQuery.isError ? <ErrorState error={sourcesQuery.error} onRetry={() => void sourcesQuery.refetch()} />
              : <div role="status" aria-label={t('common.loading')}><ListSkeleton rows={4} /></div>}
          </Tabs.Content>
        ) : <MigrationSourcesTab sources={sources} model={sourceModel} onAddSource={() => setAddDialogOpen(true)}>
          <MigrationDiscovery
            selectedSourceId={selectedSourceId}
            hostedRepos={hostedRepos}
            openStartJobModal={openStartJobModal}
            model={discovery}
          />
        </MigrationSourcesTab>}
        {jobsQuery.isError || jobsQuery.isPending ? (
          <Tabs.Content value="jobs">
            {jobsQuery.isError ? <ErrorState error={jobsQuery.error} onRetry={() => void jobsQuery.refetch()} />
              : <div role="status" aria-label={t('common.loading')}><ListSkeleton rows={4} /></div>}
          </Tabs.Content>
        ) : <MigrationJobsTab
          jobs={jobs}
          hostedRepos={hostedRepos}
          selectedJob={selectedJob}
          selectedJobId={selectedJobId}
          pollingJobId={pollingJobId}
          workbenchView={workbenchView}
          workbenchSourceWide={workbenchSourceWide}
          setWorkbenchView={setWorkbenchView}
          setWorkbenchSourceWide={setWorkbenchSourceWide}
          selectJobForWorkbench={selectJobForWorkbench}
          handleJobAccepted={handleJobAccepted}
        />}
      </Tabs.Root>
    </div>
  );
}
