import { useEffect, useState } from 'react';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Layers, ShieldCheck } from 'lucide-react';
import {
  getRepositoryRetention,
  runRepositoryRetention,
  upsertRepositoryRetention,
} from '../../client/sdk.gen';
import { Button } from '../../components/ui/Button';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { TextInput } from '../../components/ui/Input';
import { NumberInput } from '../../components/ui/NumberInput';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { AppSwitch } from '../../components/ui/Switch';
import { useToast } from '../../components/ui/Toast';
import { formatBytes, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { hasSemanticRetentionSummary, resolveRetentionVersionGrouping } from '../../lib/m4Payloads';
import type { Repository } from '../../client/types.gen';

export function RepositoryRetentionTab({ repo, active }: { repo: Repository; active: boolean }) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const { id } = repo;
  const [confirmExecRetentionOpen, setConfirmExecRetentionOpen] = useState(false);
  const [maxAgeDays, setMaxAgeDays] = useState(30);
  const [keepLastVersions, setKeepLastVersions] = useState(5);
  const [pathPrefix, setPathPrefix] = useState('');
  const [includeRegex, setIncludeRegex] = useState('');
  const [excludeRegex, setExcludeRegex] = useState('');
  const [minSizeBytes, setMinSizeBytes] = useState(0);
  const [retentionEnabled, setRetentionEnabled] = useState(true);

  const retentionQuery = useQuery({
    queryKey: ['repository', id, 'retention'],
    enabled: active && Boolean(id),
    retry: false,
    queryFn: async () => unwrap(await getRepositoryRetention({ path: { id } })),
  });

  useEffect(() => {
    if (retentionQuery.data) {
      setMaxAgeDays(retentionQuery.data.maxAgeDays ?? 30);
      setKeepLastVersions(retentionQuery.data.keepLastVersions ?? 5);
      setPathPrefix(retentionQuery.data.pathPrefix ?? '');
      setIncludeRegex(retentionQuery.data.includeRegex ?? '');
      setExcludeRegex(retentionQuery.data.excludeRegex ?? '');
      setMinSizeBytes(retentionQuery.data.minSizeBytes ?? 0);
      setRetentionEnabled(Boolean(retentionQuery.data.enabled));
    }
  }, [retentionQuery.data]);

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
            includeRegex: includeRegex.trim(),
            excludeRegex: excludeRegex.trim(),
            minSizeBytes,
          },
        }),
      ),
    onSuccess: () => {
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['repository', id, 'retention'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const runRetentionMut = useMutation({
    mutationFn: async (dryRun: boolean) =>
      unwrap(await runRepositoryRetention({ path: { id }, body: { dryRun } })),
    onSuccess: (res) => {
      setConfirmExecRetentionOpen(false);
      toast.success(res.dryRun ? t('repoDetail.dryRun') : t('toast.retentionDone'));
      void qc.invalidateQueries({ queryKey: ['repository', id] });
    },
    onError: (err) => toast.apiError(err),
  });


  return (
    <>
      <Tabs.Content value="retention" className="min-h-0 flex-1 overflow-y-auto data-[state=inactive]:hidden">
        {(() => {
          const grouping = resolveRetentionVersionGrouping(retentionQuery.data, repo.format);
          const groupingLabel =
            grouping === 'maven_snapshot_build'
              ? t('retention.groupingMavenSnapshot')
              : grouping === 'oci_manifest_digest'
                ? t('retention.groupingOciManifest')
                : t('retention.groupingAsset');
          const keepUnitHint =
            grouping === 'maven_snapshot_build'
              ? t('retention.keepUnitMaven')
              : grouping === 'oci_manifest_digest'
                ? t('retention.keepUnitOci')
                : t('retention.keepUnitAsset');
          const runResult = runRetentionMut.data;
          const semantic = hasSemanticRetentionSummary(runResult) ? runResult.semantic : null;
          const deletedPaths = runResult?.deletedPaths ?? [];

          return (
            <div className="max-w-4xl space-y-5 px-6 py-5">
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div>
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {t('repoDetail.retentionTitle')}
                    </span>
                    <StatusBadge
                      tone={grouping === 'asset' ? 'neutral' : 'info'}
                      dot={false}
                      className="font-mono text-[10px]"
                    >
                      <Layers className="h-3 w-3" />
                      {grouping}
                    </StatusBadge>
                  </div>
                  {retentionQuery.data && (
                    <div className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('repoDetail.lastRun', { time: formatDate(retentionQuery.data.lastRunAt) })}
                    </div>
                  )}
                </div>
              </div>

              {/* Dynamic Version Grouping & Keep-Last Unit Explanation */}
              <div
                className="flex items-start gap-2.5 rounded-lg border px-3.5 py-2.5 text-xs"
                style={{
                  backgroundColor: grouping === 'asset' ? 'var(--bg-subtle)' : 'var(--status-info-bg)',
                  borderColor: grouping === 'asset' ? 'var(--border-subtle)' : 'var(--status-info-border)',
                  color: grouping === 'asset' ? 'var(--text-secondary)' : 'var(--status-info-text)',
                }}
              >
                <Layers className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
                <div className="space-y-0.5">
                  <div className="font-semibold">
                    {t('retention.groupingLabel')}: {groupingLabel}
                  </div>
                  <p className="text-[11px] leading-relaxed opacity-90">{keepUnitHint}</p>
                </div>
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

              <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
                <TextInput
                  label={t('repoDetail.includeRegex')}
                  value={includeRegex}
                  onChange={setIncludeRegex}
                  placeholder=".*-SNAPSHOT\\..*"
                />
                <TextInput
                  label={t('repoDetail.excludeRegex')}
                  value={excludeRegex}
                  onChange={setExcludeRegex}
                  placeholder="^releases/.*"
                />
                <NumberInput
                  label={t('repoDetail.minSizeBytes')}
                  value={minSizeBytes}
                  onChange={setMinSizeBytes}
                  min={0}
                  max={10737418240}
                  step={1048576}
                  unit="B"
                />
              </div>

              <AppSwitch
                checked={retentionEnabled}
                onCheckedChange={setRetentionEnabled}
                label={t('repoDetail.enablePolicy')}
              />

              <div className="flex flex-wrap gap-2">
                <Button variant="primary" disabled={saveRetentionMut.isPending} onClick={() => saveRetentionMut.mutate()}>
                  {saveRetentionMut.isPending ? t('common.saving') : t('common.save')}
                </Button>
                <Button variant="secondary" disabled={runRetentionMut.isPending} onClick={() => runRetentionMut.mutate(true)}>
                  {t('repoDetail.dryRun')}
                </Button>
                <Button variant="danger" disabled={runRetentionMut.isPending} onClick={() => setConfirmExecRetentionOpen(true)}>
                  {t('repoDetail.execCleanup')}
                </Button>
              </div>

              {runResult && (
                <div
                  className="space-y-3 rounded-lg border p-4"
                  style={{
                    backgroundColor: 'var(--bg-surface)',
                    borderColor: 'var(--border-strong)',
                  }}
                  data-testid="retention-run-result"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <span className="text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {runResult.dryRun
                          ? t('retention.semanticPreviewTitle')
                          : t('retention.semanticExecutedTitle')}
                      </span>
                      <StatusBadge tone={runResult.dryRun ? 'info' : 'warning'} dot={false}>
                        {runResult.dryRun ? t('platform.modeDryRun') : t('repoDetail.modeExecuted')}
                      </StatusBadge>
                    </div>
                    {semantic && semantic.protectedSharedLayers > 0 && (
                      <StatusBadge tone="success" className="text-[11px]">
                        <ShieldCheck className="h-3 w-3" />
                        {t('retention.protectedSharedBadge')} ({semantic.protectedSharedLayers})
                      </StatusBadge>
                    )}
                  </div>

                  {/* Prominent 3-Column Semantic Summary */}
                  {semantic && (
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                      <div
                        className="rounded-md border px-3.5 py-2.5"
                        style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
                      >
                        <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {t('retention.retainedGroups')}
                        </div>
                        <div
                          className="tabular-nums mt-1 font-mono text-lg font-semibold"
                          style={{ color: 'var(--text-primary)' }}
                        >
                          {semantic.retainedGroups}
                        </div>
                      </div>

                      <div
                        className="rounded-md border px-3.5 py-2.5"
                        style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
                      >
                        <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {runResult.dryRun
                            ? t('retention.deletedGroupsPreview')
                            : t('retention.deletedGroupsExecuted')}
                        </div>
                        <div
                          className="tabular-nums mt-1 font-mono text-lg font-semibold"
                          style={{
                            color:
                              semantic.deletedGroups > 0
                                ? 'var(--status-warning-text)'
                                : 'var(--text-primary)',
                          }}
                        >
                          {semantic.deletedGroups}
                        </div>
                      </div>

                      <div
                        className="rounded-md border px-3.5 py-2.5"
                        style={{
                          borderColor:
                            semantic.protectedSharedLayers > 0
                              ? 'var(--status-success-border)'
                              : 'var(--border-subtle)',
                          backgroundColor:
                            semantic.protectedSharedLayers > 0
                              ? 'var(--status-success-bg)'
                              : 'var(--bg-subtle)',
                        }}
                      >
                        <div
                          className="text-[11px]"
                          style={{
                            color:
                              semantic.protectedSharedLayers > 0
                                ? 'var(--status-success-text)'
                                : 'var(--text-muted)',
                          }}
                        >
                          {t('retention.protectedSharedLayers')}
                        </div>
                        <div
                          className="tabular-nums mt-1 font-mono text-lg font-semibold"
                          style={{
                            color:
                              semantic.protectedSharedLayers > 0
                                ? 'var(--status-success-text)'
                                : 'var(--text-primary)',
                          }}
                        >
                          {semantic.protectedSharedLayers}
                        </div>
                      </div>
                    </div>
                  )}

                  <div
                    className="rounded-md border px-3 py-2 text-xs"
                    style={{
                      backgroundColor: 'var(--bg-subtle)',
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-primary)',
                    }}
                  >
                    <div>
                      {t('repoDetail.retentionSummary', {
                        mode: runResult.dryRun
                          ? t('platform.modeDryRun')
                          : t('repoDetail.modeExecuted'),
                        evaluated: runResult.evaluatedCount,
                        deleted: runResult.deletedAssets,
                        bytes: formatBytes(runResult.reclaimedBytes),
                      })}
                    </div>
                    <div className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {t('retention.gcReclaimNote')}
                    </div>
                  </div>

                  {deletedPaths.length > 0 && (
                    <div className="space-y-1">
                      <div className="text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                        {t('retention.affectedPaths', { count: deletedPaths.length })}
                      </div>
                      <div
                        className="max-h-36 space-y-1 overflow-y-auto rounded border p-2 font-mono text-[11px]"
                        style={{
                          borderColor: 'var(--border-subtle)',
                          backgroundColor: 'var(--bg-code)',
                          color: 'var(--text-code)',
                        }}
                      >
                        {deletedPaths.slice(0, 20).map((p) => (
                          <div key={p} className="truncate">
                            {p}
                          </div>
                        ))}
                      </div>
                    </div>
                  )}
                </div>
              )}
            </div>
          );
        })()}
      </Tabs.Content>

      <ConfirmDialog
        open={confirmExecRetentionOpen}
        onOpenChange={setConfirmExecRetentionOpen}
        title={t('confirm.execRetentionTitle')}
        description={t('confirm.execRetentionDesc')}
        impact={t('confirm.execRetentionImpact')}
        targetName={repo.name}
        confirmCheckboxLabel={t('confirm.irreversibleAck')}
        confirmLabel={t('repoDetail.execCleanup')}
        loading={runRetentionMut.isPending}
        onConfirm={() => runRetentionMut.mutate(false)}
      />
    </>
  );
}
