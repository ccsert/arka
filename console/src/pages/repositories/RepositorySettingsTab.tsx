import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Check, HardDrive, RefreshCw, ShieldCheck } from 'lucide-react';
import { enqueueJob, listRepositories, listUsers } from '../../client/sdk.gen';
import { FormatAdvancedConfigSection } from '../../components/FormatAdvancedConfigSection';
import { Button } from '../../components/ui/Button';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { GroupMemberOrderEditor } from '../../components/ui/GroupMemberOrderEditor';
import { NumberInput } from '../../components/ui/NumberInput';
import { AppSwitch } from '../../components/ui/Switch';
import { useToast } from '../../components/ui/Toast';
import { WritePolicyBadge, WritePolicySelector } from '../../components/ui/WritePolicyBadge';
import { unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import {
  buildUpdateRepositoryWritePolicy,
  getWritePolicyChangeRisk,
  type WritePolicy,
  type WritePolicyChangeRisk,
} from '../../lib/m1Payloads';
import { isM4AdvancedConfigFormat } from '../../lib/m4Payloads';
import type { Repository } from '../../client/types.gen';

import { DeleteRepositoryGrantDialog, RepositoryGrants, useRepositoryGrants } from './RepositoryGrants';
import { ProxyDiagnostics } from './ProxyDiagnostics';
import { RepositoryPanel, repositorySection } from './RepositoryPanel';
import { RepositoryProxySettings, useRepositoryProxySettings } from './RepositoryProxySettings';
import { useRepositorySettingsMutation } from './useRepositorySettingsMutation';

export function RepositorySettingsTab({ repo, active, isAdmin, canManageRouting, canManageSelectors }: {
  repo: Repository;
  active: boolean;
  isAdmin: boolean;
  canManageRouting: boolean;
  canManageSelectors: boolean;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const { id } = repo;
  const proxy = useRepositoryProxySettings(repo.upstream);
  const updateSettingsMut = useRepositorySettingsMutation(id);
  const [writePolicy, setWritePolicy] = useState<WritePolicy>('allow');
  const [writePolicySaved, setWritePolicySaved] = useState(false);
  const [pendingWritePolicyRisk, setPendingWritePolicyRisk] = useState<{
    risk: Exclude<WritePolicyChangeRisk, null>;
    next: WritePolicy;
  } | null>(null);

  const [quotaMiB, setQuotaMiB] = useState(0);
  const [quotaWarnPercent, setQuotaWarnPercent] = useState(80);
  const [quotaSaved, setQuotaSaved] = useState(false);
  const [reindexJobId, setReindexJobId] = useState('');
  const [groupMembers, setGroupMembers] = useState<string[]>([]);
  const [groupSaved, setGroupSaved] = useState(false);
  const [groupError, setGroupError] = useState('');
  const originalQuotaMiB = Math.round((repo.quotaBytes ?? 0) / (1024 * 1024));
  const quotaDirty = quotaMiB !== originalQuotaMiB || quotaWarnPercent !== (repo.quotaWarnPercent ?? 80);
  const groupDirty = groupMembers.length !== (repo.memberIds?.length ?? 0) ||
    groupMembers.some((id, index) => id !== repo.memberIds?.[index]);

  const usersQuery = useQuery({
    queryKey: ['users'],
    enabled: active && isAdmin,
    queryFn: async () => unwrap(await listUsers()),
  });

  const formatReposQuery = useQuery({
    queryKey: ['repositories', repo.format],
    enabled: active && repo.type === 'group' && Boolean(repo.format),
    queryFn: async () =>
      unwrap(await listRepositories({ query: { format: repo.format } })),
  });

  useEffect(() => {
    setWritePolicy(repo.writePolicy);
    setQuotaMiB(Math.round((repo.quotaBytes ?? 0) / (1024 * 1024)));
    setQuotaWarnPercent(repo.quotaWarnPercent ?? 80);
    setGroupMembers(repo.memberIds ?? []);
  }, [repo]);

  const reindexMut = useMutation({
    mutationFn: async () =>
      unwrap(await enqueueJob({ body: { kind: 'metadata_reindex', repoId: id } })),
    onSuccess: (job) => {
      setReindexJobId(job.id);
      toast.success(t('toast.jobEnqueued'));
      void qc.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const grants = useRepositoryGrants({ id, active, isAdmin, canManageSelectors, usersQuery });

  return (
    <>
      <Tabs.Content value="settings" className="min-h-0 flex-1 overflow-y-auto data-[state=inactive]:hidden">
        <RepositoryPanel divided>
        <div className={repositorySection + ' grid gap-4 sm:grid-cols-2 sm:space-y-0'}>
          <div>
            <AppSwitch
              checked={repo.anonymousRead}
              disabled={updateSettingsMut.isPending}
              onCheckedChange={(checked) => updateSettingsMut.mutate({ anonymousRead: checked })}
              label={t('repos.fieldAnon')}
              description={t('repos.fieldAnonHint')}
            />
          </div>
          <div>
            <AppSwitch
              checked={repo.online}
              disabled={updateSettingsMut.isPending}
              onCheckedChange={(checked) => updateSettingsMut.mutate({ online: checked })}
              label={t('repoDetail.onlineLabel')}
              description={t('repoDetail.onlineHint')}
            />
          </div>
        </div>

        {/* Hosted Repository Write Policy */}
        {repo.type === 'hosted' && (
          <section className={repositorySection}>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                  <ShieldCheck className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                  {t('writePolicy.sectionTitle')}
                </div>
                <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('writePolicy.sectionHint')}
                </p>
              </div>
              <WritePolicyBadge policy={repo.writePolicy} showDefault />
            </div>

            <WritePolicySelector
              value={writePolicy}
              onChange={setWritePolicy}
              disabled={updateSettingsMut.isPending}
              label=""
            />

            <div className="flex items-center gap-3">
              <Button
                type="button"
                variant={writePolicy !== repo.writePolicy ? 'primary' : 'secondary'}
                disabled={writePolicy === repo.writePolicy || updateSettingsMut.isPending}
                onClick={() => {
                  const nextPolicy = buildUpdateRepositoryWritePolicy(repo.type, repo.writePolicy, writePolicy);
                  if (!nextPolicy) return;
                  const risk = getWritePolicyChangeRisk(repo.writePolicy, nextPolicy);
                  if (risk) {
                    setPendingWritePolicyRisk({ risk, next: nextPolicy });
                    return;
                  }
                  setWritePolicySaved(false);
                  updateSettingsMut.mutate(
                    { writePolicy: nextPolicy },
                    {
                      onSuccess: () => {
                        setWritePolicySaved(true);
                        setTimeout(() => setWritePolicySaved(false), 2500);
                      },
                    },
                  );
                }}
              >
                {updateSettingsMut.isPending ? t('common.saving') : t('common.save')}
              </Button>
              {writePolicySaved && (
                <span className="inline-flex items-center gap-1 text-xs" style={{ color: 'var(--status-success-text)' }}>
                  <Check className="h-3.5 w-3.5" />
                  {t('writePolicy.saved')}
                </span>
              )}
            </div>
          </section>
        )}

        {/* Group Member Resolution Priority (Nested Groups Supported) */}
        {repo.type === 'group' && (
          <section className={repositorySection}>
            <div>
              <div className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                {t('repos.fieldMembers')}
              </div>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('repoDetail.groupOrderHint')}
              </p>
              <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('repos.nestedGroupHint')}
              </p>
            </div>
            <GroupMemberOrderEditor
              eligibleMembers={(formatReposQuery.data?.items ?? []).filter(
                (r) => r.id !== repo.id,
              )}
              memberIds={groupMembers}
              onChange={(next) => {
                setGroupMembers(next);
                setGroupError('');
              }}
              disabled={updateSettingsMut.isPending}
            />
            {groupError && (
              <div
                role="alert"
                className="rounded-md border px-3 py-2 text-xs"
                style={{
                  backgroundColor: 'var(--status-danger-bg)',
                  borderColor: 'var(--status-danger-border)',
                  color: 'var(--status-danger-text)',
                }}
              >
                {groupError}
              </div>
            )}
            <div className="flex items-center gap-3">
              <Button
                type="button"
                variant={groupDirty ? 'primary' : 'secondary'}
                disabled={!groupDirty || updateSettingsMut.isPending}
                onClick={() => {
                  if (!groupDirty) return;
                  setGroupSaved(false);
                  setGroupError('');
                  updateSettingsMut.mutate(
                    { memberIds: groupMembers },
                    {
                      onSuccess: () => {
                        setGroupSaved(true);
                        setTimeout(() => setGroupSaved(false), 2400);
                      },
                      onError: (err) => {
                        setGroupError(err.message);
                      },
                    },
                  );
                }}
              >
                {updateSettingsMut.isPending ? t('common.saving') : t('common.save')}
              </Button>
              {groupSaved && (
                <span className="inline-flex items-center gap-1 text-xs" style={{ color: 'var(--status-success-text)' }}>
                  <Check className="h-3.5 w-3.5" />
                  {t('repoDetail.groupSaved')}
                </span>
              )}
            </div>
          </section>
        )}

        {/* Format-Specific Advanced Settings (RPM / APT / OHPM) */}
        {isM4AdvancedConfigFormat(repo.format) && (
          <FormatAdvancedConfigSection
            repo={repo}
            isAdmin={isAdmin}
            users={usersQuery.data?.items ?? []}
            saving={updateSettingsMut.isPending}
            onSave={(formatConfig, onDone) => {
              updateSettingsMut.mutate(
                { formatConfig },
                {
                  onSuccess: onDone,
                },
              );
            }}
          />
        )}


        {isAdmin && repo.type === 'proxy' && active && <ProxyDiagnostics key={repo.id + repo.updatedAt} id={repo.id} />}
        <RepositoryProxySettings repo={repo} canManageRouting={canManageRouting} model={proxy} updateSettingsMut={updateSettingsMut} />

        {/* Storage Capacity Quota */}
        {repo.type !== 'group' && (
          <section className={repositorySection}>
            <div>
              <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                <HardDrive className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                {t('repoDetail.quotaTitle')}
              </div>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('repoDetail.quotaHint')}
              </p>
            </div>

            <form
              onSubmit={(e) => {
                e.preventDefault();
                if (!quotaDirty) return;
                setQuotaSaved(false);
                updateSettingsMut.mutate(
                  {
                    quotaBytes: quotaMiB !== originalQuotaMiB ? quotaMiB * 1024 * 1024 : undefined,
                    quotaWarnPercent: quotaWarnPercent !== (repo.quotaWarnPercent ?? 80) ? quotaWarnPercent : undefined,
                  },
                  {
                    onSuccess: () => {
                      setQuotaSaved(true);
                      setTimeout(() => setQuotaSaved(false), 2500);
                    },
                  },
                );
              }}
              className="space-y-4"
            >
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <NumberInput
                  label={t('repos.fieldQuotaMiB')}
                  value={quotaMiB}
                  onChange={setQuotaMiB}
                  min={0}
                  max={10485760}
                  step={256}
                  unit="MiB"
                />
                <NumberInput
                  label={t('repos.fieldQuotaWarn')}
                  value={quotaWarnPercent}
                  onChange={setQuotaWarnPercent}
                  min={0}
                  max={100}
                  step={5}
                  unit="%"
                />
              </div>
              <div className="flex items-center gap-3">
                <Button type="submit" variant="primary" disabled={!quotaDirty || updateSettingsMut.isPending}>
                  {updateSettingsMut.isPending ? t('common.saving') : t('common.save')}
                </Button>
                {quotaSaved && (
                  <span className="inline-flex items-center gap-1 text-xs" style={{ color: 'var(--status-success-text)' }}>
                    <Check className="h-3.5 w-3.5" />
                    {t('repoDetail.quotaSaved')}
                  </span>
                )}
              </div>
            </form>
          </section>
        )}

        {/* Metadata Index Maintenance */}
        {isAdmin && repo.type === 'hosted' && (
          <section className={repositorySection}>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                  <RefreshCw className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                  {t('repoDetail.reindexTitle')}
                </div>
                <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('repoDetail.reindexHint')}
                </p>
              </div>
              <Button
                size="sm"
                variant="secondary"
                disabled={reindexMut.isPending}
                onClick={() => reindexMut.mutate()}
              >
                <RefreshCw className={`h-3.5 w-3.5 ${reindexMut.isPending ? 'motion-safe:animate-spin' : ''}`} />
                {t('repoDetail.reindexBtn')}
              </Button>
            </div>
            {reindexJobId && (
              <div
                className="flex items-center justify-between rounded-md border px-3 py-2 text-xs"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-primary)',
                }}
              >
                <span>
                  {t('repoDetail.reindexQueued')}: <span className="font-mono">{reindexJobId.slice(0, 8)}</span>
                </span>
                <Link to="/jobs" className="font-medium hover:underline" style={{ color: 'var(--accent-text)' }}>
                  {t('repoDetail.reindexViewJobs')}
                </Link>
              </div>
            )}
          </section>
        )}

        <RepositoryGrants model={grants} isAdmin={isAdmin} canManageSelectors={canManageSelectors} />
        </RepositoryPanel>
      </Tabs.Content>

      <ConfirmDialog
        open={Boolean(pendingWritePolicyRisk)}
        onOpenChange={(open) => {
          if (!open) setPendingWritePolicyRisk(null);
        }}
        title={
          pendingWritePolicyRisk?.risk === 'block_writes'
            ? t('confirm.writePolicyDenyTitle')
            : t('confirm.writePolicyRelaxTitle')
        }
        description={
          pendingWritePolicyRisk?.risk === 'block_writes'
            ? t('confirm.writePolicyDenyDesc')
            : t('confirm.writePolicyRelaxDesc')
        }
        impact={
          pendingWritePolicyRisk?.risk === 'block_writes'
            ? t('confirm.writePolicyDenyImpact')
            : t('confirm.writePolicyRelaxImpact')
        }
        targetName={`${repo.name} (${repo.writePolicy} → ${pendingWritePolicyRisk?.next ?? ''})`}
        confirmLabel={t('confirm.writePolicyApply')}
        variant="warning"
        loading={updateSettingsMut.isPending}
        onConfirm={() => {
          if (!pendingWritePolicyRisk) return;
          const next = pendingWritePolicyRisk.next;
          setWritePolicySaved(false);
          updateSettingsMut.mutate(
            { writePolicy: next },
            {
              onSuccess: () => {
                setPendingWritePolicyRisk(null);
                setWritePolicySaved(true);
                setTimeout(() => setWritePolicySaved(false), 2500);
              },
              onError: () => {
                setPendingWritePolicyRisk(null);
              },
            },
          );
        }}
      />

      <DeleteRepositoryGrantDialog model={grants} />
    </>
  );
}
