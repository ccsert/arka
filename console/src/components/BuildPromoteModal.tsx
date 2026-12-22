import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  Eye,
  Plus,
  Rocket,
  ShieldCheck,
  Trash2,
} from 'lucide-react';
import { promoteBuild } from '../client/sdk.gen';
import type {
  BuildDetail,
  PromoteBuildResponse,
  PropertyEntry,
  Repository,
} from '../client/types.gen';
import { Button } from './ui/Button';
import { FormatIcon } from './ui/FormatIcon';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';
import { AppSelect } from './ui/Select';
import { AppSwitch } from './ui/Switch';
import { useToast } from './ui/Toast';
import { unwrap } from '../lib/api';
import { hasRepoAction } from '../lib/m2Payloads';
import { useI18n } from '../lib/i18n';
import { buildPromoteBuildBody } from '../lib/v11Payloads';

type PromotionChoice = { source: Repository; targets: Repository[] };

export function promotionChoices(build: BuildDetail, repositories: Repository[]): PromotionChoice[] {
  const byID = new Map(repositories.map((r) => [r.id, r]));
  const choices: PromotionChoice[] = [];
  for (const pair of build.promotionTargets ?? []) {
    const source = byID.get(pair.sourceRepositoryId);
    if (!source?.online || !hasRepoAction(source, 'read')) continue;
    const targets: Repository[] = [];
    for (const id of pair.targetRepositoryIds ?? []) {
      const target = byID.get(id);
      if (target?.online && target.id !== source.id && target.type === 'hosted' && target.format === source.format &&
          target.writePolicy !== 'deny' && hasRepoAction(target, 'write')) targets.push(target);
    }
    if (targets.length) choices.push({ source, targets });
  }
  return choices;
}

export function BuildPromoteModal({
  open,
  onOpenChange,
  build,
  choices,
  isAdmin,
  onPromoted,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  build: BuildDetail;
  choices: PromotionChoice[];
  isAdmin: boolean;
  onPromoted: () => void;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const sourceRepos = choices.map((entry) => entry.source);
  const [sourceRepoId, setSourceRepoId] = useState(sourceRepos[0]?.id ?? '');
  const targetRepos = choices.find((entry) => entry.source.id === sourceRepoId)?.targets ?? [];
  const [targetRepoId, setTargetRepoId] = useState(targetRepos[0]?.id ?? '');
  const resolvedTargetRepoId = targetRepos.some((r) => r.id === targetRepoId) ? targetRepoId : '';

  const [copyProperties, setCopyProperties] = useState(true);
  const [enforcePolicyGate, setEnforcePolicyGate] = useState(true);
  const [comment, setComment] = useState('');
  const [properties, setProperties] = useState<PropertyEntry[]>([]);
  const [result, setResult] = useState<PromoteBuildResponse | null>(null);
  const [errorMsg, setErrorMsg] = useState('');

  const promoteMut = useMutation({
    mutationFn: async (dryRun: boolean) =>
      unwrap(
        await promoteBuild({
          path: { id: build.id },
          body: buildPromoteBuildBody({
            sourceRepositoryId: sourceRepoId,
            targetRepositoryId: resolvedTargetRepoId,
            comment,
            copyProperties,
            enforcePolicyGate: isAdmin ? enforcePolicyGate : true,
            dryRun,
            properties,
          }),
        }),
      ),
    onSuccess: (res, dryRun) => {
      setErrorMsg('');
      setResult(res);
      if (!dryRun && res.status === 'completed') {
        toast.success(
          t('builds.promoteSuccessToast', {
            promoted: res.promotedPaths?.length ?? 0,
            skipped: res.skippedPaths?.length ?? 0,
          }),
        );
        void qc.invalidateQueries({ queryKey: ['builds'] });
        void qc.invalidateQueries({ queryKey: ['builds', build.id] });
        onPromoted();
      }
    },
    onError: (err) => {
      setErrorMsg(err.message);
      toast.apiError(err);
    },
  });

  const canRun = Boolean(sourceRepoId && resolvedTargetRepoId && !promoteMut.isPending);

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={t('builds.promoteTitle', { name: build.name, number: build.number })}
      size="lg"
    >
      <div className="space-y-4">
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <AppSelect
            searchable
            label={t('builds.promoteSource')}
            value={sourceRepoId}
            onValueChange={(v) => {
              setSourceRepoId(v);
              setTargetRepoId(choices.find((entry) => entry.source.id === v)?.targets[0]?.id ?? '');
              setResult(null);
            }}
            options={sourceRepos.map((r) => ({
              value: r.id,
              label: r.name,
              description: `${r.format} · ${r.type}`,
              icon: <FormatIcon format={r.format} size="sm" />,
            }))}
          />
          <AppSelect
            searchable
            label={t('builds.promoteTarget')}
            value={resolvedTargetRepoId}
            onValueChange={(v) => {
              setTargetRepoId(v);
              setResult(null);
            }}
            placeholder={t('builds.promoteNoTargets')}
            options={targetRepos.map((r) => ({
              value: r.id,
              label: r.name,
              description: `${r.format} · hosted`,
              icon: <FormatIcon format={r.format} size="sm" />,
            }))}
          />
        </div>

        <TextInput
          label={t('builds.promoteComment')}
          value={comment}
          onChange={setComment}
          placeholder={t('builds.promoteCommentPlaceholder')}
        />

        <div
          className="space-y-2.5 rounded-lg border p-3"
          style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
        >
          <AppSwitch
            checked={copyProperties}
            onCheckedChange={setCopyProperties}
            label={t('builds.promoteCopyProps')}
          />
          <AppSwitch
            checked={isAdmin ? enforcePolicyGate : true}
            disabled={!isAdmin}
            onCheckedChange={setEnforcePolicyGate}
            label={t('builds.promoteEnforceGate')}
            description={!isAdmin ? t('builds.promoteGateAdminHint') : undefined}
          />
        </div>

        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('builds.promoteTargetProps')}
            </span>
            <Button
              type="button"
              size="sm"
              variant="secondary"
              onClick={() => setProperties((prev) => [...prev, { key: '', value: '' }])}
            >
              <Plus className="h-3 w-3" />
              {t('builds.promoteAddProp')}
            </Button>
          </div>
          {properties.map((row, idx) => (
            <div key={idx} className="grid grid-cols-12 gap-2">
              <div className="col-span-5">
                <TextInput
                  value={row.key}
                  onChange={(v) =>
                    setProperties((prev) => prev.map((r, i) => (i === idx ? { ...r, key: v } : r)))
                  }
                  placeholder={t('props.keyPlaceholder')}
                />
              </div>
              <div className="col-span-6">
                <TextInput
                  value={row.value}
                  onChange={(v) =>
                    setProperties((prev) => prev.map((r, i) => (i === idx ? { ...r, value: v } : r)))
                  }
                  placeholder={t('props.valuePlaceholder')}
                />
              </div>
              <div className="col-span-1 flex items-center justify-end">
                <button
                  type="button"
                  onClick={() => setProperties((prev) => prev.filter((_, i) => i !== idx))}
                  aria-label={t('common.delete')}
                  className="cursor-pointer rounded p-1.5 hover:bg-[var(--bg-hover)]"
                  style={{ color: 'var(--text-muted)' }}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          ))}
        </div>

        {errorMsg && (
          <div
            className="rounded-md border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--status-danger-bg)',
              borderColor: 'var(--status-danger-border)',
              color: 'var(--status-danger-text)',
            }}
          >
            {errorMsg}
          </div>
        )}

        {result && (
          <div
            className="space-y-2.5 rounded-lg border p-3.5 text-xs"
            style={{
              borderColor:
                result.status === 'blocked'
                  ? 'var(--status-danger-border)'
                  : 'var(--border-subtle)',
              backgroundColor:
                result.status === 'blocked'
                  ? 'var(--status-danger-bg)'
                  : 'var(--bg-subtle)',
            }}
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-1.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                {result.status === 'blocked' ? (
                  <AlertTriangle className="h-3.5 w-3.5" style={{ color: 'var(--status-danger-text)' }} />
                ) : result.status === 'completed' ? (
                  <CheckCircle2 className="h-3.5 w-3.5" style={{ color: 'var(--status-success-text)' }} />
                ) : (
                  <ShieldCheck className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
                )}
                <span>
                  {result.status === 'planned'
                    ? t('builds.promoteStatusPlanned')
                    : result.status === 'blocked'
                      ? t('builds.promoteStatusBlocked')
                      : t('builds.promoteStatusCompleted')}
                </span>
              </div>
              <div className="flex items-center gap-2 font-mono text-[11px]">
                <span style={{ color: 'var(--status-success-text)' }}>
                  {t('builds.promoteStatPromoted', { count: result.promotedPaths?.length ?? 0 })}
                </span>
                <span style={{ color: 'var(--text-muted)' }}>
                  {t('builds.promoteStatSkipped', { count: result.skippedPaths?.length ?? 0 })}
                </span>
                {(result.blockedItems?.length ?? 0) > 0 && (
                  <span style={{ color: 'var(--status-danger-text)' }}>
                    {t('builds.promoteStatBlocked', { count: result.blockedItems?.length ?? 0 })}
                  </span>
                )}
              </div>
            </div>

            {(result.blockedItems?.length ?? 0) > 0 && (
              <ul className="space-y-1 font-mono text-[11px]">
                {(result.blockedItems ?? []).map((b) => (
                  <li key={`${b.path}-${b.code}`} style={{ color: 'var(--status-danger-text)' }}>
                    {b.path} — [{b.code}] {b.message}
                  </li>
                ))}
              </ul>
            )}

            {(result.promotedPaths?.length ?? 0) > 0 && (
              <ul className="max-h-28 space-y-0.5 overflow-y-auto font-mono text-[11px]" style={{ color: 'var(--text-secondary)' }}>
                {(result.promotedPaths ?? []).map((p) => (
                  <li key={p} className="flex items-center gap-1.5">
                    <ArrowRight className="h-3 w-3 shrink-0" style={{ color: 'var(--accent)' }} />
                    <span className="truncate">{p}</span>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}

        <div className="flex flex-wrap justify-end gap-2 pt-1">
          <Button type="button" variant="secondary" onClick={() => onOpenChange(false)}>
            {t('common.close')}
          </Button>
          <Button
            type="button"
            variant="secondary"
            disabled={!canRun}
            onClick={() => promoteMut.mutate(true)}
          >
            <Eye className="h-3.5 w-3.5" />
            {promoteMut.isPending ? t('builds.previewing') : t('builds.promotePreviewBtn')}
          </Button>
          <Button
            type="button"
            variant="primary"
            disabled={!canRun}
            onClick={() => promoteMut.mutate(false)}
          >
            <Rocket className="h-3.5 w-3.5" />
            {promoteMut.isPending ? t('builds.promoting') : t('builds.promoteExecuteBtn')}
          </Button>
        </div>
      </div>
    </Modal>
  );
}
