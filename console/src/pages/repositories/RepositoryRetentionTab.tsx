import { useRetentionRevision } from '../../lib/retentionRevision';
import { useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowRight, Layers, ShieldCheck } from 'lucide-react';
import {
  getRepositoryRetention,
  runRepositoryRetention,
  upsertRepositoryRetention,
} from '../../client/sdk.gen';
import { Button } from '../../components/ui/Button';
import { CopyButton } from '../../components/ui/CopyButton';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { TextInput } from '../../components/ui/Input';
import { NumberInput } from '../../components/ui/NumberInput';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { AppSelect } from '../../components/ui/Select';
import { useToast } from '../../components/ui/Toast';
import { ApiError, formatBytes, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { hasSemanticRetentionSummary, resolveRetentionVersionGrouping } from '../../lib/m4Payloads';
import type { Repository, RetentionRule, RetentionRunRequest, UpsertRetentionPolicyRequest } from '../../client/types.gen';
import { retentionTemplates, type RetentionTemplate } from '../../lib/retentionTemplates';
import { HoldManager } from '../../components/RetentionHolds';
import { BackgroundPreview } from './BackgroundPreview';
import { RetentionProtection } from './RetentionProtection';
import { RecoverySettings } from './RetentionRecovery';
import { DailyRetention, RetentionHistory } from './RetentionOperations';
import { RepositoryPanel } from './RepositoryPanel';
import { RetentionRuleGroups, emptyRetentionRule } from './RetentionRuleGroups';

export function RepositoryRetentionTab({ repo, active }: { repo: Repository; active: boolean }) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const { id } = repo;
  const [confirmExecRetentionOpen, setConfirmExecRetentionOpen] = useState(false);
  const [edits, setEdits] = useState<{ rule: UpsertRetentionPolicyRequest; version?: string }>();
  const resultPanel = useRef<HTMLDivElement>(null);
  const [expiredPlan, setExpiredPlan] = useState('');
  const [visibleCandidates, setVisibleCandidates] = useState(20);

  const retentionQuery = useQuery({
    queryKey: ['repository', id, 'retention'],
    enabled: active && Boolean(id) && repo.type !== 'group',
    retry: false,
    queryFn: async () => unwrap(await getRepositoryRetention({ path: { id } })),
  });

  const saved = retentionQuery.data;
  const bindings = saved?.bindings ?? [];
  const managed = bindings.length > 0;
  const notConfigured = retentionQuery.error instanceof ApiError && retentionQuery.error.status === 404;
  const ready = retentionQuery.isSuccess || notConfigured;
  const baseline: UpsertRetentionPolicyRequest = {
    enabled: saved?.enabled ?? false, manualOnly: saved?.manualOnly ?? false,
    maxAgeDays: saved?.maxAgeDays ?? 30, keepLastVersions: saved?.keepLastVersions ?? 5,
    pathPrefix: saved?.pathPrefix ?? '', includeRegex: saved?.includeRegex ?? '',
    excludeRegex: saved?.excludeRegex ?? '', minSizeBytes: saved?.minSizeBytes ?? 0,
    rules: saved?.rules ?? [],
  };
  const rule = managed ? baseline : edits?.rule ?? baseline;
  const { enabled, manualOnly, maxAgeDays, keepLastVersions, pathPrefix = '', includeRegex = '',
    excludeRegex = '', minSizeBytes = 0, rules = [] } = rule;
  const changedElsewhere = Boolean(edits && edits.version !== saved?.updatedAt);
  const dirty = !managed && (!saved || changedElsewhere || JSON.stringify(rule) !== JSON.stringify(baseline));
  const mode = !enabled ? 'off' : manualOnly ? 'manual' : 'scheduled';
  const savedMode = !saved?.enabled ? 'off' : saved.manualOnly ? 'manual' : 'scheduled';
  const revision = useRetentionRevision(id);
  const previewKey = JSON.stringify([saved?.updatedAt, rule, revision]);
  const body: UpsertRetentionPolicyRequest = {
    ...rule, includeRegex: includeRegex.trim(), excludeRegex: excludeRegex.trim(),
    rules: repo.type === 'hosted' ? rules.map((group) => ({
      ...group, pathPrefix: group.pathPrefix?.trim(), includeRegex: group.includeRegex?.trim(),
    })) : undefined,
  };

  const saveRetentionMut = useMutation({
    mutationFn: async (input: UpsertRetentionPolicyRequest) =>
      unwrap(await upsertRepositoryRetention({ path: { id }, body: input })),
    onSuccess: (policy) => {
      runRetentionMut.reset();
      qc.setQueryData(['repository', id, 'retention'], policy);
      setEdits(undefined);
      toast.success(t('toast.saved'));
    },
    onError: (err) => {
      toast.apiError(err);
      if (err instanceof ApiError && err.status === 409) void retentionQuery.refetch();
    },
  });

  const runRetentionMut = useMutation({
    mutationFn: async ({ input }: { input: RetentionRunRequest; key: string }) =>
      unwrap(await runRepositoryRetention({ path: { id }, body: input })),
    onSuccess: (res) => {
      setVisibleCandidates(20);
      setConfirmExecRetentionOpen(false);
      if (!res.dryRun) {
        toast.success(t('toast.retentionDone'));
        void qc.invalidateQueries({ queryKey: ['repository', id] });
        void qc.invalidateQueries({ queryKey: ['repositories'] });
        void qc.invalidateQueries({ queryKey: ['search'] });
      }
    },
    onError: (err) => {
      setConfirmExecRetentionOpen(false);
      if (err instanceof ApiError && err.status === 409) {
        toast.error(t('retention.stale'));
        void retentionQuery.refetch();
      } else toast.apiError(err);
    },
  });

  const runResult = runRetentionMut.variables?.key === previewKey ? runRetentionMut.data : undefined;
  const { planId, expiresAt } = runResult ?? {};
  useEffect(() => {
    if (runResult && active) resultPanel.current?.scrollIntoView?.({ block: 'nearest' });
  }, [runResult, active]);
  useEffect(() => {
    if (!planId || !expiresAt) return;
    const timer = window.setTimeout(() => setExpiredPlan(planId), Math.max(0, Date.parse(expiresAt) - Date.now()));
    return () => window.clearTimeout(timer);
  }, [planId, expiresAt]);
  const expired = Boolean(planId && planId === expiredPlan);
  const canExecute = Boolean(ready && !dirty && saved?.enabled && runResult?.dryRun &&
    runResult.deletedAssets > 0 && planId && expiresAt && !expired);
  const busy = saveRetentionMut.isPending || runRetentionMut.isPending;
  const templates = retentionTemplates(repo);
  const canUseTemplates = ready && !busy;
  function change(patch: Partial<UpsertRetentionPolicyRequest>) {
    if (busy) return;
    setEdits({ rule: { ...rule, ...patch }, version: edits ? edits.version : saved?.updatedAt });
    runRetentionMut.reset();
    setConfirmExecRetentionOpen(false);
  }
  function applyTemplate(template: RetentionTemplate) {
    change({ ...template.rule, manualOnly: false, rules: [] });
    toast.success(t('retention.templateDraft'));
  }
  function preview() {
    runRetentionMut.mutate({ key: previewKey, input: dirty
      ? { dryRun: true, draft: body }
      : { dryRun: true, expectedUpdatedAt: saved?.updatedAt } });
  }

  if (repo.type === 'group') return (
    <Tabs.Content value="retention" className="px-6 py-5 text-sm text-[var(--text-secondary)]">
      {t('retention.groupOnly')}
    </Tabs.Content>
  );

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
          const semantic = hasSemanticRetentionSummary(runResult) ? runResult.semantic : null;
          const deletedPaths = runResult?.deletedPaths ?? [];
          const reasons = new Map(runResult?.candidates?.map((c) => [c.path, c]));
          const reasonFor = (p: string) => {
            const candidate = reasons.get(p);
            if (candidate?.derived) return t('retention.derivedReason');
            if (candidate?.policies?.length) return t('library.selected', { names: candidate.policies.join(' · ') });
            return t('retention.matchingGroups', { groups: candidate?.ruleGroups?.join(', ') ?? '' });
          };
          const idleSupported = grouping === 'asset';
          const prefixOnly = (group: RetentionRule) => Boolean(!keepLastVersions && group.pathPrefix?.trim() &&
            !group.includeRegex?.trim() && !group.minSizeBytes && !group.maxAgeDays && !group.idleDays);
          const invalidPrefix = prefixOnly(rule) || rules.some(prefixOnly);
          const badRule = invalidPrefix || rules.some((rule) => emptyRetentionRule(rule) || (!idleSupported && Boolean(rule.idleDays)));

          return (
            <RepositoryPanel>
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div>
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {t('repoDetail.retentionTitle')}
                    </span>
                    <StatusBadge
                      tone={savedMode === 'scheduled' ? 'warning' : 'neutral'}
                      dot={false}
                      className="font-mono text-[10px]"
                    >
                      <Layers className="h-3 w-3" />
                      {t(`retention.mode.${savedMode}`)}
                    </StatusBadge>
                  </div>
                  {retentionQuery.data && (
                    <div className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('repoDetail.lastRun', { time: formatDate(retentionQuery.data.lastRunAt) })}
                    </div>
                  )}
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  {repo.type === 'hosted' && (notConfigured || saved?.fileProtectionSupported) &&
                    <HoldManager key={id} id={id} name={repo.name} busy={busy} changed={() => runRetentionMut.reset()} />}
                  <RetentionHistory key={id} id={id} name={repo.name} />
                  {repo.type === 'hosted' && <Link to={`/retention?repo=${id}`} className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-[var(--accent-text)] transition-colors hover:bg-[var(--bg-hover)] hover:underline">
                    {t('nav.retention')} <ArrowRight className="size-3" />
                  </Link>}
                </div>
              </div>

              {saved?.fileProtectionSupported && <RetentionProtection key={id + saved.updatedAt + '-guard'} policy={saved} name={repo.name}
                busy={busy || dirty || !ready} />}
              {saved?.recoverySupported && <RecoverySettings key={id + saved.updatedAt + '-recovery'} policy={saved} name={repo.name}
                busy={busy || dirty || !ready} />}
              {managed && saved && <DailyRetention key={id + saved.updatedAt} name={repo.name} policy={saved}
                preview={expired ? undefined : runResult} busy={busy || !ready} />}
              {managed ? <div className="divide-y divide-[var(--border-subtle)] border-y border-[var(--border-subtle)] text-xs">
                <p className="py-3 text-[var(--text-secondary)]">{t('library.merged')} {groupingLabel}</p>
                {bindings.map((item) => <div key={item.id} className="flex flex-wrap items-center justify-between gap-2 py-3">
                  <span className="break-all font-medium">{item.name} · v{item.version}</span>
                  <code className="break-all text-[var(--text-secondary)]">{item.pathPrefix || t('library.all')}</code>
                  <span>{item.protectOnly ? t('library.protect') : t(item.keepLatest && item.maxAgeDays ? 'library.summary' : item.keepLatest ? 'library.countOnly' : 'library.ageOnly', { keep: item.keepLatest, age: item.maxAgeDays })}</span>
                </div>)}
              </div> : <fieldset className="min-w-0 space-y-5" disabled={busy || !ready}>
                {templates.length > 0 && <section aria-labelledby="retention-template-heading" className="space-y-2.5">
                  <header className="flex flex-wrap items-baseline justify-between gap-1">
                    <h2 id="retention-template-heading" className="text-[13px] font-semibold">{t('retention.templatesTitle')}</h2>
                    <span className="text-xs text-[var(--text-muted)]">
                      {t(saved ? 'retention.templateExistingHint' : 'retention.templateNewHint')}
                    </span>
                  </header>
                  <div className="grid gap-2.5 sm:grid-cols-2">
                    {templates.map((template) => (
                      <button key={template.id} type="button" disabled={!canUseTemplates}
                        onClick={() => applyTemplate(template)}
                        className="group flex min-w-0 cursor-pointer items-center justify-between gap-3 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-3 text-left transition-colors hover:border-[var(--border-hover)] hover:bg-[var(--bg-hover)] focus-visible:outline-2 focus-visible:outline-[var(--accent)] disabled:cursor-not-allowed disabled:opacity-55">
                        <span className="min-w-0">
                          <span className="block text-[13px] font-medium">{t(`retention.template.${template.id}`)}</span>
                          <span className="mt-0.5 block text-xs text-[var(--text-muted)]">{t(`retention.templateDesc.${template.id}`)}</span>
                        </span>
                        <ArrowRight className="h-4 w-4 shrink-0 text-[var(--text-muted)] group-hover:text-[var(--accent)]" aria-hidden="true" />
                      </button>
                    ))}
                  </div>
                </section>}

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

                {rules.length > 0 && <header className="space-y-0.5">
                  <h3 className="text-xs font-semibold">{t('retention.ruleGroupNumber', { n: 1 })}</h3>
                  <p className="text-xs text-[var(--text-muted)]">{t('retention.groupOneGlobal')}</p>
                </header>}
                <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
                  <NumberInput
                    label={t(grouping === 'asset' ? 'repoDetail.keepLast' : grouping === 'maven_snapshot_build' ? 'retention.keepBuilds' : 'retention.keepDigests')}
                    value={keepLastVersions}
                    onChange={(keepLastVersions) => change({ keepLastVersions })}
                    min={0}
                    max={10000}
                  />
                  <NumberInput
                    label={t('repoDetail.maxAge')}
                    value={maxAgeDays}
                    onChange={(maxAgeDays) => change({ maxAgeDays })}
                    min={0}
                    max={3650}
                    unit="d"
                  />
                  <TextInput
                    label={t('repoDetail.pathPrefix')}
                    value={pathPrefix}
                    onChange={(pathPrefix) => change({ pathPrefix })}
                    placeholder={grouping === 'oci_manifest_digest' ? 'manifests/tags/' : 'ci/'}
                  />
                </div>

                <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
                  <TextInput
                    label={t('repoDetail.includeRegex')}
                    value={includeRegex}
                    onChange={(includeRegex) => change({ includeRegex })}
                    placeholder="^ci/.*"
                  />
                  <TextInput
                    label={t('repoDetail.excludeRegex')}
                    value={excludeRegex}
                    onChange={(excludeRegex) => change({ excludeRegex })}
                    placeholder="^releases/.*"
                  />
                  <NumberInput
                    label={t('repoDetail.minSizeBytes')}
                    value={minSizeBytes}
                    onChange={(minSizeBytes) => change({ minSizeBytes })}
                    min={0}
                    max={10737418240}
                    step={1}
                    unit="B"
                  />
                </div>

                {repo.type === 'hosted' && <RetentionRuleGroups rules={rules} onChange={(rules) => change({ rules })} idleSupported={idleSupported} />}

                <div className="grid items-end gap-3 sm:grid-cols-3">
                  <AppSelect ariaLabel={t('retention.mode')} label={t('retention.mode')} value={mode} disabled={busy || !ready}
                    options={(['off', 'manual', 'scheduled'] as const).map((value) => ({ value, label: t(`retention.mode.${value}`) }))}
                    onValueChange={(value) => change({ enabled: value !== 'off', manualOnly: value === 'manual' })} />
                  <p className="pb-1 text-xs text-[var(--text-secondary)] sm:col-span-2">
                    {t(`retention.hint.${mode}`)}
                    {mode === 'scheduled' && saved && (' ' + (saved.scheduleIntervalSeconds
                      ? t('retention.interval', { seconds: saved.scheduleIntervalSeconds }) : t('retention.schedulerOff')))}
                  </p>
                </div>
              </fieldset>}

              <div className="space-y-1 text-xs text-[var(--text-muted)]">
                <p>{t('retention.ageBasis')}</p>
                {grouping === 'oci_manifest_digest' && <p>{t('retention.tagExample')} <code className="break-all">^manifests/tags/.*/(latest|stable|prod)$</code></p>}
                {invalidPrefix && <p role="alert">{t('retention.prefixOnly')}</p>}
                {changedElsewhere && <p role="alert">{t('retention.changedElsewhere')}</p>}
                {dirty && savedMode === 'scheduled' && <p className="text-[var(--status-warning-text)]">{t('retention.stillActive')}</p>}
                {dirty && <p role="status">{t('retention.saveBeforePreview')}</p>}
                <p>{t('background.hint')}</p>
                {!dirty && saved?.enabled && !canExecute && <p>{t('retention.previewBeforeExecute')}</p>}
                {retentionQuery.isError && !notConfigured && <div role="alert">
                  {retentionQuery.error.message}{' '}
                  <Button size="sm" variant="ghost" onClick={() => void retentionQuery.refetch()}>{t('common.retry')}</Button>
                </div>}
              </div>
              <div className="flex flex-wrap gap-2">
                <Button variant="primary" disabled={!ready || badRule || busy} onClick={preview}>
                  {t('repoDetail.dryRun')}
                </Button>
                <BackgroundPreview repoId={id} name={repo.name} active={active} revision={saved?.updatedAt}
                  disabled={!ready || dirty || busy || badRule} />
                {!managed && <Button variant="secondary" disabled={!ready || !dirty || changedElsewhere || badRule || busy ||
                  (mode === 'scheduled' && !runResult?.dryRun)}
                  onClick={() => saveRetentionMut.mutate({ ...body, createOnly: notConfigured || undefined, expectedUpdatedAt: saved?.updatedAt })}>
                  {saveRetentionMut.isPending ? t('common.saving') : t('common.save')}
                </Button>}
                {edits && <Button variant="ghost" disabled={busy} onClick={() => {
                  setEdits(undefined);
                  runRetentionMut.reset();
                }}>{t('retention.discard')}</Button>}
                <Button variant="danger" disabled={!canExecute || busy} onClick={() => setConfirmExecRetentionOpen(true)}>
                  {t('repoDetail.execCleanup')}
                </Button>
              </div>

              {runRetentionMut.data?.dryRun && !runResult && (
                <p role="status" className="text-xs text-[var(--status-warning-text)]">{t('retention.stale')}</p>
              )}
              {runResult && (
                <div
                  className="space-y-3 rounded-lg border p-4"
                  style={{
                    backgroundColor: 'var(--bg-surface)',
                    borderColor: 'var(--border-strong)',
                  }}
                  ref={resultPanel}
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

                  {Boolean(runResult.guardedFiles) && <p className="text-xs text-[var(--status-success-text)]">
                    {t('guard.count', { count: runResult.guardedFiles ?? 0 })}
                  </p>}
                  {runResult.dryRun && <p role="status" className="text-xs text-[var(--text-secondary)]">
                    {dirty ? t('retention.draftPreview') : expired ? t('retention.stale') : expiresAt
                      ? t('retention.expires', { time: formatDate(expiresAt) }) : t('retention.hint.off')}
                  </p>}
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
                      {t(runResult.dryRun ? 'retention.dryRunSummary' : 'retention.executedSummary', {
                        evaluated: runResult.evaluatedCount,
                        deleted: runResult.deletedAssets,
                        bytes: formatBytes(runResult.reclaimedBytes),
                      })}
                    </div>
                    <div className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {Boolean(runResult.companionCount) && <span className="mr-1">{t('dirDelete.companions', { count: runResult.companionCount ?? 0 })}</span>}
                      {t(runResult.dryRun ? 'retention.previewNotDeleted' : 'retention.gcReclaimNote')}
                    </div>
                  </div>

                  {deletedPaths.length > 0 && (
                    <div className="space-y-1">
                      <div className="flex items-center justify-between gap-2 text-[11px] font-medium text-[var(--text-muted)]">
                        <span>{t('retention.affectedPaths', { count: deletedPaths.length })}</span>
                        <div className="flex flex-wrap gap-1">
                          <CopyButton value={deletedPaths.join('\n')} label={t('retention.copyPaths')} />
                          {reasons.size > 0 && <CopyButton
                            value={deletedPaths.map((p) => p + '\t' + (reasons.has(p) ? reasonFor(p) : '')).join('\n')}
                            label={t('retention.copyReasons')} />}
                        </div>
                      </div>
                      <div
                        className="max-h-36 space-y-1 overflow-y-auto rounded border p-2 font-mono text-[11px]"
                        style={{
                          borderColor: 'var(--border-subtle)',
                          backgroundColor: 'var(--bg-code)',
                          color: 'var(--text-code)',
                        }}
                      >
                        {deletedPaths.slice(0, visibleCandidates).map((p) => (
                          <div key={p} className="break-all" title={p}>
                            {p}
                            {reasons.has(p) && <p className="font-sans text-[var(--text-muted)]">
                              {reasonFor(p)}
                            </p>}
                          </div>
                        ))}
                      </div>
                      {deletedPaths.length > visibleCandidates && <Button size="sm" variant="ghost"
                        onClick={() => setVisibleCandidates((n) => n + 50)}>{t('browser.loadMore')}</Button>}
                    </div>
                  )}
                </div>
              )}
            </RepositoryPanel>
          );
        })()}
      </Tabs.Content>

      <ConfirmDialog
        open={confirmExecRetentionOpen && canExecute}
        onOpenChange={setConfirmExecRetentionOpen}
        title={t('confirm.execRetentionTitle')}
        description={t('confirm.execRetentionDesc', { count: runResult?.deletedAssets ?? 0, bytes: formatBytes(runResult?.reclaimedBytes ?? 0), time: formatDate(expiresAt) })}
        impact={saved?.recoveryDays ? t('recovery.cleanupImpact', { days: saved.recoveryDays }) : t('confirm.execRetentionImpact')}
        targetName={repo.name}
        confirmCheckboxLabel={t(saved?.recoveryDays ? 'recovery.cleanupAck' : 'confirm.irreversibleAck')}
        confirmLabel={t('repoDetail.execCleanup')}
        loading={runRetentionMut.isPending}
        onConfirm={() => { if (canExecute && planId) runRetentionMut.mutate({ key: previewKey, input: { dryRun: false, planId } }); }}
      />
    </>
  );
}
