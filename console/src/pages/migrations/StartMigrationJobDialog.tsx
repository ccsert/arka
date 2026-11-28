import { useMemo, useState, type FormEvent } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { Info, Play } from 'lucide-react';
import { discoverMigrationSourceRepositories, startMigrationJob } from '../../client/sdk.gen';
import type { MigrationJob, MigrationSource, Repository } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { TextInput } from '../../components/ui/Input';
import { Modal } from '../../components/ui/Modal';
import { AppSelect } from '../../components/ui/Select';
import { AppSwitch } from '../../components/ui/Switch';
import { useToast } from '../../components/ui/Toast';
import { unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import {
  buildStartMigrationJobBody,
  resolveCutoverDryRunState,
  supportsMigrationCutover,
} from '../../lib/m3Payloads';

export interface MigrationJobPreset {
  sourceId?: string;
  sourceRepoName?: string;
  targetRepoId?: string;
}

export function useStartMigrationJob({ selectedSourceId, sources, hostedRepos, isAdmin, handleJobAccepted, selectJobForWorkbench }: {
  selectedSourceId: string;
  sources: MigrationSource[];
  hostedRepos: Repository[];
  isAdmin: boolean;
  handleJobAccepted: (job: MigrationJob) => void;
  selectJobForWorkbench: (jobId: string, switchTab?: boolean) => void;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const [startJobDialogOpen, setStartJobDialogOpen] = useState(false);
  const [jobFormSourceId, setJobFormSourceId] = useState('');
  const [jobFormSourceRepo, setJobFormSourceRepo] = useState('');
  const [jobFormTargetRepoId, setJobFormTargetRepoId] = useState('');
  const [jobFormCutover, setJobFormCutover] = useState(true);
  const [jobFormDryRun, setJobFormDryRun] = useState(false);

  const jobFormDiscoveryQuery = useQuery({
    queryKey: ['migrations', 'discover', jobFormSourceId],
    enabled: isAdmin && startJobDialogOpen && Boolean(jobFormSourceId),
    queryFn: async () =>
      unwrap(await discoverMigrationSourceRepositories({ path: { id: jobFormSourceId } })),
  });

  const startJobMut = useMutation({
    mutationFn: async (args: {
      sourceId: string;
      sourceDriver: string | null | undefined;
      sourceRepoName: string;
      targetRepoId: string;
      cutover: boolean;
      dryRun: boolean;
    }) =>
      unwrap(
        await startMigrationJob({
          body: buildStartMigrationJobBody(args),
        }),
      ),
    onSuccess: (createdJob) => {
      setStartJobDialogOpen(false);
      handleJobAccepted(createdJob);
      toast.success(t('toast.migStarted'), {
        action: {
          label: t('toast.migViewJobs'),
          onClick: () => selectJobForWorkbench(createdJob.id, true),
        },
      });
    },
    onError: (err) => toast.apiError(err),
  });

  const sourceById = useMemo(
    () => new Map(sources.map((s) => [s.id, s])),
    [sources],
  );

  const openStartJobModal = (preset?: MigrationJobPreset) => {
    const nextSourceId = preset?.sourceId || selectedSourceId || sources[0]?.id || '';
    const nextSource = sources.find((s) => s.id === nextSourceId);
    const canCutover = supportsMigrationCutover(nextSource?.driver);
    setJobFormSourceId(nextSourceId);
    setJobFormSourceRepo(preset?.sourceRepoName ?? '');
    setJobFormTargetRepoId(preset?.targetRepoId ?? hostedRepos[0]?.id ?? '');
    setJobFormCutover(canCutover);
    setJobFormDryRun(false);
    setStartJobDialogOpen(true);
  };

  const selectedJobFormSource = sourceById.get(jobFormSourceId);
  const jobFormSupportsCutover = supportsMigrationCutover(selectedJobFormSource?.driver);
  const jobFormDiscoveredRepos = (jobFormDiscoveryQuery.data?.items ?? []).filter((r) => r.supported);
  const selectedDiscoveredMeta = jobFormDiscoveredRepos.find((r) => r.name === jobFormSourceRepo);
  const jobFormTargetOptions = selectedDiscoveredMeta?.format
    ? hostedRepos.filter((r) => r.format === selectedDiscoveredMeta.format)
    : hostedRepos;

  return {
    openStartJobModal, startJobDialogOpen, setStartJobDialogOpen, startJobMut,
    jobFormSourceId, setJobFormSourceId, jobFormSourceRepo, setJobFormSourceRepo,
    jobFormTargetRepoId, setJobFormTargetRepoId, jobFormCutover, setJobFormCutover,
    jobFormDryRun, setJobFormDryRun, jobFormSupportsCutover, jobFormDiscoveredRepos,
    jobFormTargetOptions, selectedJobFormSource, sourceById,
  };
}

export function StartMigrationJobDialog({ sources, hostedRepos, model }: {
  sources: MigrationSource[];
  hostedRepos: Repository[];
  model: ReturnType<typeof useStartMigrationJob>;
}) {
  const { t } = useI18n();
  const {
    startJobDialogOpen, setStartJobDialogOpen, startJobMut,
    jobFormSourceId, setJobFormSourceId, jobFormSourceRepo, setJobFormSourceRepo,
    jobFormTargetRepoId, setJobFormTargetRepoId, jobFormCutover, setJobFormCutover,
    jobFormDryRun, setJobFormDryRun, jobFormSupportsCutover, jobFormDiscoveredRepos,
    jobFormTargetOptions, selectedJobFormSource, sourceById,
  } = model;
  return (
    <Modal
      open={startJobDialogOpen}
      onOpenChange={(open) => {
        if (!startJobMut.isPending) setStartJobDialogOpen(open);
      }}
      title={t('mig.newJobTitle')}
      description={t('mig.newJobDesc')}
      size="lg"
    >
      <form
        onSubmit={(e: FormEvent) => {
          e.preventDefault();
          if (!jobFormSourceId || !jobFormSourceRepo.trim() || !jobFormTargetRepoId || startJobMut.isPending) {
            return;
          }
          startJobMut.mutate({
            sourceId: jobFormSourceId,
            sourceDriver: selectedJobFormSource?.driver,
            sourceRepoName: jobFormSourceRepo,
            targetRepoId: jobFormTargetRepoId,
            cutover: jobFormCutover,
            dryRun: jobFormDryRun,
          });
        }}
        className="space-y-4"
      >
        <AppSelect
          label={t('mig.fieldSource')}
          value={jobFormSourceId}
          placeholder={t('mig.fieldSourcePlaceholder')}
          onValueChange={(val) => {
            setJobFormSourceId(val);
            setJobFormSourceRepo('');
            const nextSrc = sourceById.get(val);
            const nextSupports = supportsMigrationCutover(nextSrc?.driver);
            const resolved = resolveCutoverDryRunState(
              { cutover: jobFormCutover, dryRun: jobFormDryRun },
              { cutover: nextSupports ? jobFormCutover : false },
              nextSupports,
            );
            setJobFormCutover(resolved.cutover);
            setJobFormDryRun(resolved.dryRun);
          }}
          options={sources.map((s) => ({
            value: s.id,
            label: `${s.name} (${s.driver})`,
          }))}
        />

        {jobFormDiscoveredRepos.length > 0 ? (
          <AppSelect
            label={t('mig.fieldSourceRepo')}
            value={jobFormSourceRepo}
            placeholder={t('mig.fieldSourceRepoPlaceholder')}
            onValueChange={(val) => {
              setJobFormSourceRepo(val);
              const found = jobFormDiscoveredRepos.find((r) => r.name === val);
              if (found?.format) {
                const firstMatch = hostedRepos.find((r) => r.format === found.format);
                if (firstMatch) setJobFormTargetRepoId(firstMatch.id);
              }
            }}
            options={jobFormDiscoveredRepos.map((r) => ({
              value: r.name,
              label: `${r.name} (${r.rawFormat} → ${r.format})`,
            }))}
          />
        ) : (
          <TextInput
            label={t('mig.fieldSourceRepo')}
            value={jobFormSourceRepo}
            onChange={setJobFormSourceRepo}
            required
            placeholder="maven-releases"
          />
        )}

        <AppSelect
          label={t('mig.fieldTargetRepo')}
          value={jobFormTargetRepoId}
          placeholder={t('mig.fieldTargetRepoPlaceholder')}
          onValueChange={setJobFormTargetRepoId}
          options={jobFormTargetOptions.map((r) => ({
            value: r.id,
            label: `${r.name} (${r.format})`,
          }))}
        />

        <div
          className="space-y-3 rounded-lg border p-3.5"
          style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
        >
          {jobFormSupportsCutover ? (
            <AppSwitch
              checked={jobFormCutover}
              disabled={startJobMut.isPending}
              onCheckedChange={(checked) => {
                const next = resolveCutoverDryRunState(
                  { cutover: jobFormCutover, dryRun: jobFormDryRun },
                  { cutover: checked },
                  true,
                );
                setJobFormCutover(next.cutover);
                setJobFormDryRun(next.dryRun);
              }}
              label={t('mig.cutoverToggle')}
              description={t('mig.cutoverToggleDesc')}
            />
          ) : selectedJobFormSource ? (
            <div className="flex items-center gap-2 text-xs" style={{ color: 'var(--text-muted)' }}>
              <Info className="h-3.5 w-3.5 shrink-0" />
              <span>{t('mig.cutoverNexusOnlyHint', { driver: selectedJobFormSource.driver })}</span>
            </div>
          ) : null}

          <div className="border-t pt-3" style={{ borderColor: 'var(--border-subtle)' }}>
            <AppSwitch
              checked={jobFormDryRun}
              disabled={startJobMut.isPending || (jobFormSupportsCutover && jobFormCutover)}
              onCheckedChange={(checked) => {
                const next = resolveCutoverDryRunState(
                  { cutover: jobFormCutover, dryRun: jobFormDryRun },
                  { dryRun: checked },
                  jobFormSupportsCutover,
                );
                setJobFormCutover(next.cutover);
                setJobFormDryRun(next.dryRun);
              }}
              label={t('mig.dryRunToggle')}
              description={t('mig.dryRunToggleDesc')}
            />
            {jobFormSupportsCutover && jobFormCutover && (
              <div
                className="mt-2.5 flex items-start gap-2 rounded-md border px-2.5 py-2 text-[11px]"
                style={{
                  backgroundColor: 'var(--status-info-bg)',
                  borderColor: 'var(--status-info-border)',
                  color: 'var(--status-info-text)',
                }}
              >
                <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                <span>{t('mig.cutoverMutexHint')}</span>
              </div>
            )}
          </div>
        </div>

        {startJobMut.isError && (
          <div
            className="rounded-md border px-2.5 py-2 text-xs"
            style={{
              backgroundColor: 'var(--status-danger-bg)',
              borderColor: 'var(--status-danger-border)',
              color: 'var(--status-danger-text)',
            }}
          >
            {startJobMut.error.message}
          </div>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <Button
            type="button"
            variant="secondary"
            disabled={startJobMut.isPending}
            onClick={() => setStartJobDialogOpen(false)}
          >
            {t('common.cancel')}
          </Button>
          <Button
            type="submit"
            variant="primary"
            disabled={
              !jobFormSourceId ||
              !jobFormSourceRepo.trim() ||
              !jobFormTargetRepoId ||
              startJobMut.isPending
            }
          >
            <Play className="h-3.5 w-3.5" />
            {startJobMut.isPending ? t('mig.startingJob') : t('mig.startJobSubmit')}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
