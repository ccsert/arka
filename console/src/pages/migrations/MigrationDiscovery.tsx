import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Play, RefreshCw, ShieldCheck, X } from 'lucide-react';
import {
  discoverMigrationSourceRepositories,
  provisionFromMigrationSource,
  verifyMigrationParity,
} from '../../client/sdk.gen';
import type { VerifyMigrationResponse, Repository } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { FormatIcon } from '../../components/ui/FormatIcon';
import { AppSelect } from '../../components/ui/Select';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { AppSwitch } from '../../components/ui/Switch';
import { useToast } from '../../components/ui/Toast';
import { unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

import type { MigrationJobPreset } from './StartMigrationJobDialog';

export function useMigrationDiscovery(selectedSourceId: string, isAdmin: boolean) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [pendingProvisionMode, setPendingProvisionMode] = useState<'hosted' | 'pull_through_proxy' | 'preserve_topology' | null>(null);
  const [provisionAnonRead, setProvisionAnonRead] = useState(false);
  const [targetByRemote, setTargetByRemote] = useState<Record<string, string>>({});
  const [verifyingRepo, setVerifyingRepo] = useState('');
  const [parityReport, setParityReport] = useState<VerifyMigrationResponse | null>(null);
  const discoveryQuery = useQuery({
    queryKey: ['migrations', 'discover', selectedSourceId],
    enabled: isAdmin && Boolean(selectedSourceId),
    queryFn: async () =>
      unwrap(await discoverMigrationSourceRepositories({ path: { id: selectedSourceId } })),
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

  return {
    pendingProvisionMode, setPendingProvisionMode, provisionAnonRead, setProvisionAnonRead,
    targetByRemote, setTargetByRemote, verifyingRepo, parityReport, setParityReport,
    discoveryQuery, provisionMut, verifyParityMut,
  };
}

export function MigrationDiscovery({ selectedSourceId, hostedRepos, openStartJobModal, model }: {
  selectedSourceId: string;
  hostedRepos: Repository[];
  openStartJobModal: (preset: MigrationJobPreset) => void;
  model: ReturnType<typeof useMigrationDiscovery>;
}) {
  const { t } = useI18n();
  const {
    pendingProvisionMode, setPendingProvisionMode, provisionAnonRead, setProvisionAnonRead,
    targetByRemote, setTargetByRemote, verifyingRepo, parityReport, setParityReport,
    discoveryQuery, provisionMut, verifyParityMut,
  } = model;
  return (
    <>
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
                variant="secondary"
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
                <RefreshCw className={`h-3.5 w-3.5 ${discoveryQuery.isFetching ? 'motion-safe:animate-spin' : ''}`} />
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
            <table className="w-full text-left text-[13px]">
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
                  const exactMatch = matchingTargets.find((r) => r.name === remote.name);
                  const defaultTarget = exactMatch?.id ?? (matchingTargets.length === 1 ? matchingTargets[0]?.id ?? '' : '');
                  const chosenTarget = targetByRemote[remote.name] ?? defaultTarget;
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
                              placeholder={t('mig.selectTargetPlaceholder')}
                              options={matchingTargets.map((m) => ({ value: m.id, label: m.name }))}
                              className="w-56"
                            />
                          ) : (
                            <span className="text-xs" style={{ color: 'var(--text-muted)' }}>
                              {t('mig.noMatchingTarget')}
                            </span>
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
                              variant="secondary"
                              onClick={() =>
                                openStartJobModal({
                                  sourceId: selectedSourceId,
                                  sourceRepoName: remote.name,
                                  targetRepoId: chosenTarget,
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
    </>
  );
}
