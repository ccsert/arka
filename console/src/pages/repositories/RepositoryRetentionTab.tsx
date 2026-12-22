import { useEffect, useState } from 'react';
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
import { AppSwitch } from '../../components/ui/Switch';
import { useToast } from '../../components/ui/Toast';
import { ApiError, formatBytes, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { hasSemanticRetentionSummary, resolveRetentionVersionGrouping } from '../../lib/m4Payloads';
import type { Repository, RetentionRule, UpsertRetentionPolicyRequest } from '../../client/types.gen';
import { retentionTemplates, type RetentionTemplate } from '../../lib/retentionTemplates';
import { RepositoryPanel } from './RepositoryPanel';
import { RetentionRuleGroups, emptyRetentionRule } from './RetentionRuleGroups';

export function RepositoryRetentionTab({ repo, active }: { repo: Repository; active: boolean }) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const { id } = repo;
  const [confirmExecRetentionOpen, setConfirmExecRetentionOpen] = useState(false);
  const [resultRevision, setResultRevision] = useState('');
  const [visibleCandidates, setVisibleCandidates] = useState(20);
  const [maxAgeDays, setMaxAgeDays] = useState(30);
  const [keepLastVersions, setKeepLastVersions] = useState(5);
  const [pathPrefix, setPathPrefix] = useState('');
  const [includeRegex, setIncludeRegex] = useState('');
  const [excludeRegex, setExcludeRegex] = useState('');
  const [minSizeBytes, setMinSizeBytes] = useState(0);
  const [rules, setRules] = useState<RetentionRule[]>([]);
  const [retentionEnabled, setRetentionEnabled] = useState(false);

  const retentionQuery = useQuery({
    queryKey: ['repository', id, 'retention'],
    enabled: active && Boolean(id),
    retry: false,
    queryFn: async () => unwrap(await getRepositoryRetention({ path: { id } })),
  });

  function fillRule(rule: UpsertRetentionPolicyRequest, preserveExtras = false) {
    if (!preserveExtras) setRules(rule.rules ?? []);
    setMaxAgeDays(rule.maxAgeDays);
    setKeepLastVersions(rule.keepLastVersions);
    setPathPrefix(rule.pathPrefix ?? '');
    setIncludeRegex(rule.includeRegex ?? '');
    setExcludeRegex(rule.excludeRegex ?? '');
    setMinSizeBytes(rule.minSizeBytes ?? 0);
    setRetentionEnabled(rule.enabled);
  }

  useEffect(() => {
    if (retentionQuery.data) fillRule({ ...retentionQuery.data, rules: retentionQuery.data.rules ?? undefined });
  }, [retentionQuery.data]);

  const saved = retentionQuery.data;
  const notConfigured = retentionQuery.error instanceof ApiError && retentionQuery.error.status === 404;
  const dirty = !saved || saved.enabled !== retentionEnabled || saved.maxAgeDays !== maxAgeDays ||
    saved.keepLastVersions !== keepLastVersions || (saved.pathPrefix ?? '') !== pathPrefix ||
    (saved.includeRegex ?? '') !== includeRegex.trim() || (saved.excludeRegex ?? '') !== excludeRegex.trim() ||
    (saved.minSizeBytes ?? 0) !== minSizeBytes || JSON.stringify(saved.rules ?? []) !== JSON.stringify(rules);

  const saveRetentionMut = useMutation({
    mutationFn: async (body: UpsertRetentionPolicyRequest) =>
      unwrap(await upsertRepositoryRetention({ path: { id }, body })),
    onSuccess: (policy, rule) => {
      runRetentionMut.reset();
      qc.setQueryData(['repository', id, 'retention'], policy);
      toast.success(t(rule.createOnly && !rule.enabled ? 'retention.templateCreated' : 'toast.saved'));
    },
    onError: (err, rule) => {
      toast.apiError(err);
      if (rule.createOnly && err instanceof ApiError && err.status === 409) void retentionQuery.refetch();
    },
  });

  const runRetentionMut = useMutation({
    mutationFn: async (dryRun: boolean) =>
      unwrap(await runRepositoryRetention({ path: { id }, body: { dryRun } })),
    onSuccess: (res) => {
      setResultRevision(saved?.updatedAt ?? '');
      setVisibleCandidates(20);
      setConfirmExecRetentionOpen(false);
      toast.success(res.dryRun ? t('repoDetail.dryRun') : t('toast.retentionDone'));
      void qc.invalidateQueries({ queryKey: ['repository', id] });
    },
    onError: (err) => toast.apiError(err),
  });


  const runResult = !dirty && saved?.updatedAt === resultRevision ? runRetentionMut.data : undefined;
  const canExecute = Boolean(saved?.enabled && runResult?.dryRun && runResult.deletedAssets > 0);
  const templates = retentionTemplates(repo);
  const canUseTemplates = (Boolean(saved) || notConfigured) && !saveRetentionMut.isPending && !runRetentionMut.isPending;
  const applyTemplate = (template: RetentionTemplate) => {
    if (!canUseTemplates) return;
    if (notConfigured) {
      saveRetentionMut.mutate({ ...template.rule, createOnly: true });
    } else {
      fillRule(template.rule, true);
      runRetentionMut.reset();
      toast.success(t('retention.templateDraft'));
    }
  };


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
          const reasonFor = (p: string) => reasons.get(p)?.derived ? t('retention.derivedReason')
            : t('retention.matchingGroups', { groups: reasons.get(p)?.ruleGroups?.join(', ') ?? '' });
          const idleSupported = grouping === 'asset';
          const badRule = rules.some((rule) => emptyRetentionRule(rule) || (!idleSupported && Boolean(rule.idleDays)));

          return (
            <RepositoryPanel>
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
                      className="group flex min-w-0 items-center justify-between gap-3 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-3 text-left hover:border-[var(--border-strong)] hover:bg-[var(--bg-hover)] focus-visible:outline-2 focus-visible:outline-[var(--accent)] disabled:opacity-55">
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

              {repo.type === 'hosted' && <RetentionRuleGroups rules={rules} onChange={setRules} idleSupported={idleSupported} />}

              <AppSwitch
                checked={retentionEnabled}
                onCheckedChange={setRetentionEnabled}
                label={t('repoDetail.enablePolicy')}
                description={t('retention.enableSchedules')}
              />

              <div className="space-y-1 text-xs text-[var(--text-muted)]">
                <p>{t('retention.ageBasis')}</p>
                {grouping === 'oci_manifest_digest' && <p>{t('retention.tagExample')} <code className="break-all">^manifests/tags/.*/(latest|stable|prod)$</code></p>}
                {dirty && <p role="status">{t('retention.saveBeforePreview')}</p>}
                {!dirty && saved?.enabled && !canExecute && <p>{t('retention.previewBeforeExecute')}</p>}
                {retentionQuery.isError && !notConfigured && <div role="alert">
                  {retentionQuery.error.message}{' '}
                  <Button size="sm" variant="ghost" onClick={() => void retentionQuery.refetch()}>{t('common.retry')}</Button>
                </div>}
              </div>
              <div className="flex flex-wrap gap-2">
                <Button variant="primary" disabled={!dirty || badRule || (!saved && !notConfigured) || saveRetentionMut.isPending || runRetentionMut.isPending} onClick={() => saveRetentionMut.mutate({
                  enabled: retentionEnabled, maxAgeDays, keepLastVersions, pathPrefix,
                  includeRegex: includeRegex.trim(), excludeRegex: excludeRegex.trim(), minSizeBytes,
                  rules: repo.type === 'hosted' ? rules.map((rule) => ({
                    ...rule, pathPrefix: rule.pathPrefix?.trim(), includeRegex: rule.includeRegex?.trim(),
                  })) : undefined,
                  createOnly: notConfigured || undefined,
                })}>
                  {saveRetentionMut.isPending ? t('common.saving') : t('common.save')}
                </Button>
                <Button variant="secondary" disabled={dirty || saveRetentionMut.isPending || runRetentionMut.isPending} onClick={() => runRetentionMut.mutate(true)}>
                  {t('repoDetail.dryRun')}
                </Button>
                <Button variant="danger" disabled={!canExecute || saveRetentionMut.isPending || runRetentionMut.isPending} onClick={() => setConfirmExecRetentionOpen(true)}>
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
        description={t('confirm.execRetentionDesc')}
        impact={t('confirm.execRetentionImpact')}
        targetName={repo.name}
        confirmCheckboxLabel={t('confirm.irreversibleAck')}
        confirmLabel={t('repoDetail.execCleanup')}
        loading={runRetentionMut.isPending}
        onConfirm={() => { if (canExecute) runRetentionMut.mutate(false); }}
      />
    </>
  );
}
