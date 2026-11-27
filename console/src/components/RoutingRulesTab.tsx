import { useMemo, useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  AlertTriangle,
  CheckCircle2,
  FlaskConical,
  Pencil,
  Play,
  Plus,
  Route,
  ShieldAlert,
  ShieldCheck,
  Trash2,
  X,
} from 'lucide-react';
import {
  createRoutingRule,
  deleteRoutingRule,
  listRoutingRules,
  testRoutingRule,
  updateRoutingRule,
} from '../client/sdk.gen';
import type { RoutingRule, RoutingRuleTestResult } from '../client/types.gen';
import { ApiError, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import {
  buildRoutingRuleDraftTestRequest,
  buildRoutingRuleInput,
  parseLineList,
  type RoutingMode,
} from '../lib/m2Payloads';
import { useRepositoryDirectory } from '../lib/repositoryQueries';
import { Button } from './ui/Button';
import { ConfirmDialog } from './ui/ConfirmDialog';
import { EmptyState } from './ui/EmptyState';
import { ErrorState } from './ui/ErrorState';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';
import { StatusBadge } from './ui/StatusBadge';
import { TableSkeleton } from './ui/TableSkeleton';
import { Textarea } from './ui/Textarea';
import { useToast } from './ui/Toast';

const PATH_EXAMPLES = [
  '/com/company/secret/1.0.jar',
  '/org/apache/commons/1.0/commons-1.0.jar',
  '/query?denied=1',
] as const;

export function RoutingRulesTab() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<RoutingRule | null>(null);
  const [pendingDelete, setPendingDelete] = useState<RoutingRule | null>(null);
  const [deleteConflict, setDeleteConflict] = useState<{
    name: string;
    detail: string;
    references: string[];
  } | null>(null);

  const rulesQuery = useQuery({
    queryKey: ['routing-rules'],
    queryFn: async () => unwrap(await listRoutingRules()),
  });

  const reposQuery = useRepositoryDirectory();
  const repoIdByName = useMemo(() => {
    const map = new Map<string, string>();
    for (const r of reposQuery.data?.items ?? []) {
      map.set(r.name, r.id);
    }
    return map;
  }, [reposQuery.data]);

  const deleteMut = useMutation({
    mutationFn: async (rule: RoutingRule) => {
      setDeleteConflict(null);
      await unwrapVoid(await deleteRoutingRule({ path: { id: rule.id } }));
      return rule;
    },
    onSuccess: () => {
      setPendingDelete(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['routing-rules'] });
    },
    onError: (err, rule) => {
      setPendingDelete(null);
      if (err instanceof ApiError && err.status === 409) {
        setDeleteConflict({
          name: rule.name,
          detail: err.message,
          references: err.references,
        });
      }
      toast.apiError(err);
    },
  });

  const rules = rulesQuery.data?.items ?? [];

  const openCreate = () => {
    setEditing(null);
    setDialogOpen(true);
  };

  const openEdit = (rule: RoutingRule) => {
    setEditing(rule);
    setDialogOpen(true);
  };

  return (
    <div className="max-w-5xl space-y-4 px-6 py-5">
      {deleteConflict && (
        <div
          role="alert"
          className="rounded-lg border px-4 py-3 text-xs"
          style={{
            backgroundColor: 'var(--status-warning-bg)',
            borderColor: 'var(--status-warning-border)',
            color: 'var(--status-warning-text)',
          }}
        >
          <div className="flex items-start justify-between gap-3">
            <div className="flex items-start gap-2">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
              <div className="space-y-1.5">
                <div className="font-semibold">
                  {t('routing.deleteConflictTitle')} ({deleteConflict.name})
                </div>
                <p className="opacity-90">{t('routing.deleteConflictBody')}</p>
                {deleteConflict.references.length > 0 ? (
                  <div className="flex flex-wrap gap-1.5">
                    {deleteConflict.references.map((repoName) => {
                      const repoId = repoIdByName.get(repoName);
                      if (repoId) {
                        return (
                          <Link
                            key={repoName}
                            to={`/repositories/${repoId}?tab=settings`}
                            className="inline-flex items-center rounded border px-2 py-0.5 font-mono text-[11px] font-medium hover:underline"
                            style={{
                              backgroundColor: 'var(--bg-surface)',
                              borderColor: 'var(--status-warning-border)',
                              color: 'var(--text-primary)',
                            }}
                          >
                            {repoName}
                          </Link>
                        );
                      }
                      return (
                        <span
                          key={repoName}
                          className="inline-flex items-center rounded border px-2 py-0.5 font-mono text-[11px] font-medium"
                          style={{
                            backgroundColor: 'var(--bg-surface)',
                            borderColor: 'var(--status-warning-border)',
                            color: 'var(--text-primary)',
                          }}
                        >
                          {repoName}
                        </span>
                      );
                    })}
                  </div>
                ) : (
                  <p className="font-mono text-[11px]">{deleteConflict.detail}</p>
                )}
              </div>
            </div>
            <button
              type="button"
              onClick={() => setDeleteConflict(null)}
              aria-label={t('common.close')}
              className="cursor-pointer rounded p-0.5 hover:bg-[var(--bg-hover)]"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      )}

      <section
        className="overflow-hidden rounded-lg border"
        style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
      >
        <div
          className="flex flex-wrap items-center justify-between gap-2 border-b px-5 py-2.5"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <div>
            <span
              className="flex items-center gap-1.5 text-xs font-medium"
              style={{ color: 'var(--text-secondary)' }}
            >
              <Route className="h-3.5 w-3.5" />
              {t('routing.title')} ({rules.length})
            </span>
            <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
              {t('routing.subtitle')}
            </p>
          </div>
          <Button size="sm" variant="primary" onClick={openCreate}>
            <Plus className="h-3.5 w-3.5" />
            {t('routing.new')}
          </Button>
        </div>

        {rulesQuery.isError ? (
          <ErrorState error={rulesQuery.error} onRetry={() => void rulesQuery.refetch()} />
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead
                className="border-b text-[11px] font-medium uppercase tracking-wider"
                style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
              >
                <tr>
                  <th className="whitespace-nowrap px-5 py-2.5">{t('routing.colName')}</th>
                  <th className="whitespace-nowrap px-4 py-2.5">{t('routing.colMode')}</th>
                  <th className="whitespace-nowrap px-4 py-2.5">{t('routing.colMatchers')}</th>
                  <th className="hidden whitespace-nowrap px-4 py-2.5 md:table-cell">
                    {t('routing.colUpdated')}
                  </th>
                  <th className="whitespace-nowrap px-5 py-2.5 text-right">{t('repos.colActions')}</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {rulesQuery.isLoading ? (
                  <TableSkeleton rows={3} columns={5} />
                ) : rules.length === 0 ? (
                  <tr>
                    <td colSpan={5}>
                      <EmptyState
                        icon={<Route className="h-4 w-4" />}
                        title={t('routing.empty')}
                        description={t('routing.emptyDesc')}
                        action={
                          <Button size="sm" variant="primary" onClick={openCreate}>
                            <Plus className="h-3.5 w-3.5" />
                            {t('routing.new')}
                          </Button>
                        }
                      />
                    </td>
                  </tr>
                ) : (
                  rules.map((rule) => {
                    const matchers = rule.matchers ?? [];
                    return (
                      <tr key={rule.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                        <td className="px-5 py-3 align-top">
                          <div className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                            {rule.name}
                          </div>
                          {rule.description && (
                            <div className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              {rule.description}
                            </div>
                          )}
                        </td>
                        <td className="whitespace-nowrap px-4 py-3 align-top">
                          <StatusBadge tone={rule.mode === 'allow' ? 'success' : 'danger'}>
                            {rule.mode === 'allow' ? t('routing.modeAllow') : t('routing.modeBlock')}
                          </StatusBadge>
                        </td>
                        <td className="max-w-sm px-4 py-3 align-top">
                          <div className="flex items-center gap-1.5">
                            <span
                              className="tabular-nums shrink-0 rounded border px-1.5 py-0.5 font-mono text-[10px]"
                              style={{
                                backgroundColor: 'var(--bg-subtle)',
                                borderColor: 'var(--border-subtle)',
                                color: 'var(--text-secondary)',
                              }}
                            >
                              {matchers.length}
                            </span>
                            {matchers[0] && (
                              <code
                                className="min-w-0 max-w-[260px] truncate rounded border px-1.5 py-0.5 font-mono text-[11px]"
                                style={{
                                  backgroundColor: 'var(--bg-code)',
                                  borderColor: 'var(--border-subtle)',
                                  color: 'var(--text-code)',
                                }}
                                title={matchers.join('\n')}
                              >
                                {matchers[0]}
                              </code>
                            )}
                          </div>
                        </td>
                        <td
                          className="tabular-nums hidden whitespace-nowrap px-4 py-3 align-top md:table-cell"
                          style={{ color: 'var(--text-muted)' }}
                        >
                          {formatDate(rule.updatedAt)}
                        </td>
                        <td className="whitespace-nowrap px-5 py-3 text-right align-top">
                          <div className="inline-flex items-center gap-1">
                            <Button
                              size="sm"
                              variant="secondary"
                              onClick={() => openEdit(rule)}
                              aria-label={t('routing.edit')}
                              title={t('routing.edit')}
                            >
                              <Pencil className="h-3 w-3" />
                            </Button>
                            <button
                              type="button"
                              onClick={() => setPendingDelete(rule)}
                              className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                              style={{ color: 'var(--text-muted)' }}
                              title={t('common.delete')}
                              aria-label={t('common.delete')}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <RoutingRuleDialog
        key={editing?.id ?? (dialogOpen ? 'create-open' : 'create-closed')}
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        initial={editing}
        onSaved={(wasEdit) => {
          setDialogOpen(false);
          toast.success(wasEdit ? t('toast.saved') : t('toast.created'));
          void qc.invalidateQueries({ queryKey: ['routing-rules'] });
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingDelete)}
        onOpenChange={(open) => {
          if (!open) setPendingDelete(null);
        }}
        title={t('confirm.deleteRoutingTitle')}
        description={t('confirm.deleteRoutingDesc')}
        targetName={pendingDelete?.name}
        confirmLabel={t('common.delete')}
        loading={deleteMut.isPending}
        onConfirm={() => {
          if (pendingDelete) deleteMut.mutate(pendingDelete);
        }}
      />
    </div>
  );
}

function RoutingRuleDialog({
  open,
  onOpenChange,
  initial,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  initial: RoutingRule | null;
  onSaved: (wasEdit: boolean) => void;
}) {
  const { t } = useI18n();
  const isEdit = Boolean(initial);

  const [name, setName] = useState(initial?.name ?? '');
  const [description, setDescription] = useState(initial?.description ?? '');
  const [mode, setMode] = useState<RoutingMode>(initial?.mode ?? 'block');
  const [matchersText, setMatchersText] = useState((initial?.matchers ?? []).join('\n'));

  // Online Path Tester state
  const [testPath, setTestPath] = useState('/com/company/secret/1.0.jar');
  const [testResult, setTestResult] = useState<RoutingRuleTestResult | null>(null);
  const [testError, setTestError] = useState('');

  const matcherList = parseLineList(matchersText);

  const saveMut = useMutation({
    mutationFn: async () => {
      const body = buildRoutingRuleInput({ name, description, mode, matchersText });
      if (isEdit && initial) {
        return unwrap(await updateRoutingRule({ path: { id: initial.id }, body }));
      }
      return unwrap(await createRoutingRule({ body }));
    },
    onSuccess: () => onSaved(isEdit),
  });

  const testMut = useMutation({
    mutationFn: async () => {
      setTestError('');
      return unwrap(
        await testRoutingRule({
          body: buildRoutingRuleDraftTestRequest({
            path: testPath,
            mode,
            matchersText,
          }),
        }),
      );
    },
    onSuccess: (res) => {
      setTestResult(res);
    },
    onError: (err) => {
      setTestResult(null);
      setTestError(err.message);
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim() || matcherList.length === 0) return;
    saveMut.mutate();
  };

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={isEdit ? t('routing.edit') : t('routing.new')}
      size="xl"
    >
      <form onSubmit={handleSubmit} className="space-y-4">
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <TextInput
            label={t('routing.fieldName')}
            value={name}
            onChange={setName}
            required
            placeholder="block-internal-coords"
          />
          <TextInput
            label={t('routing.fieldDesc')}
            value={description}
            onChange={setDescription}
            placeholder="..."
          />
        </div>

        {/* Mode Segmented Cards */}
        <div>
          <div className="mb-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
            {t('routing.fieldMode')}
          </div>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2" role="radiogroup">
            {(
              [
                {
                  value: 'block' as const,
                  title: t('routing.modeBlockTitle'),
                  desc: t('routing.modeBlockDesc'),
                  icon: ShieldAlert,
                },
                {
                  value: 'allow' as const,
                  title: t('routing.modeAllowTitle'),
                  desc: t('routing.modeAllowDesc'),
                  icon: ShieldCheck,
                },
              ] as const
            ).map((opt) => {
              const selected = mode === opt.value;
              const Icon = opt.icon;
              return (
                <button
                  key={opt.value}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  onClick={() => {
                    setMode(opt.value);
                    setTestResult(null);
                  }}
                  className="flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors"
                  style={{
                    borderColor: selected ? 'var(--accent)' : 'var(--border-subtle)',
                    backgroundColor: selected ? 'var(--accent-soft)' : 'var(--bg-surface)',
                  }}
                >
                  <span
                    className="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-md border"
                    style={{
                      borderColor: selected ? 'var(--accent)' : 'var(--border-subtle)',
                      backgroundColor: 'var(--bg-surface)',
                      color: selected ? 'var(--accent-text)' : 'var(--text-muted)',
                    }}
                  >
                    <Icon className="h-3.5 w-3.5" />
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {opt.title}
                    </div>
                    <p className="mt-0.5 text-[11px] leading-relaxed" style={{ color: 'var(--text-muted)' }}>
                      {opt.desc}
                    </p>
                  </div>
                </button>
              );
            })}
          </div>
        </div>

        <div className="space-y-1">
          <div className="flex items-center justify-between text-xs">
            <span className="font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('routing.fieldMatchers')}
              <span className="ml-0.5" style={{ color: 'var(--status-danger-text)' }}>
                *
              </span>
            </span>
            <span className="tabular-nums font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
              {t('routing.matcherCount', { count: matcherList.length })}
            </span>
          </div>
          <Textarea
            value={matchersText}
            onChange={(val) => {
              setMatchersText(val);
              setTestError('');
            }}
            rows={4}
            mono
            required
            placeholder={'^/com/company/secret/.*\n^/query\\?denied=1$'}
            hint={t('routing.fieldMatchersHint')}
          />
        </div>

        {/* Built-in Online Path Tester */}
        <div
          className="space-y-3 rounded-lg border p-3.5"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
          }}
        >
          <div>
            <div className="flex items-center gap-1.5 text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
              <FlaskConical className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
              {t('routing.testerTitle')}
            </div>
            <p className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
              {t('routing.testerSubtitle')}
            </p>
          </div>

          <div className="flex flex-col gap-2 sm:flex-row sm:items-end">
            <div className="min-w-0 flex-1">
              <TextInput
                label={t('routing.testerPathLabel')}
                value={testPath}
                onChange={(val) => {
                  setTestPath(val);
                  setTestError('');
                }}
                placeholder={t('routing.testerPathPlaceholder')}
                className="font-mono"
              />
            </div>
            <Button
              type="button"
              variant="secondary"
              disabled={!testPath.trim() || matcherList.length === 0 || testMut.isPending}
              onClick={() => testMut.mutate()}
            >
              <Play className="h-3.5 w-3.5" />
              {testMut.isPending ? t('routing.testerTesting') : t('routing.testerRunBtn')}
            </Button>
          </div>

          <div className="flex flex-wrap gap-1.5">
            {PATH_EXAMPLES.map((sample) => (
              <button
                key={sample}
                type="button"
                onClick={() => setTestPath(sample)}
                className="cursor-pointer rounded border px-1.5 py-0.5 font-mono text-[10px] transition-colors hover:bg-[var(--bg-hover)]"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-secondary)',
                }}
              >
                {sample}
              </button>
            ))}
          </div>

          {testError && (
            <div
              className="rounded-md border px-2.5 py-2 text-xs"
              style={{
                backgroundColor: 'var(--status-danger-bg)',
                borderColor: 'var(--status-danger-border)',
                color: 'var(--status-danger-text)',
              }}
            >
              {testError}
            </div>
          )}

          {testResult && (
            <div
              className="space-y-2 rounded-md border p-3 text-xs"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: testResult.allowed
                  ? 'var(--status-success-border)'
                  : 'var(--status-danger-border)',
              }}
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <StatusBadge tone={testResult.allowed ? 'success' : 'danger'}>
                  {testResult.allowed ? t('routing.testerAllowed') : t('routing.testerBlocked')}
                </StatusBadge>
                <div className="flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  <span>{t('routing.testerNormalized')}:</span>
                  <code
                    className="rounded border px-1.5 py-0.5 font-mono"
                    style={{
                      backgroundColor: 'var(--bg-code)',
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-code)',
                    }}
                  >
                    {testResult.normalizedPath}
                  </code>
                </div>
              </div>

              {testResult.matched && testResult.matcher ? (
                <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
                  <CheckCircle2 className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--accent)' }} />
                  <span style={{ color: 'var(--text-secondary)' }}>{t('routing.testerMatchedRule')}:</span>
                  <code
                    className="rounded border px-1.5 py-0.5 font-mono font-medium"
                    style={{
                      backgroundColor: 'var(--accent-soft)',
                      borderColor: 'var(--accent-border)',
                      color: 'var(--accent-text)',
                    }}
                  >
                    {testResult.matcher}
                  </code>
                </div>
              ) : (
                <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {t('routing.testerNoMatch')}
                </div>
              )}
            </div>
          )}
        </div>

        {saveMut.isError && (
          <div
            className="rounded-md border px-2.5 py-2 text-xs"
            style={{
              backgroundColor: 'var(--status-danger-bg)',
              borderColor: 'var(--status-danger-border)',
              color: 'var(--status-danger-text)',
            }}
          >
            {saveMut.error.message}
          </div>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <Button type="button" variant="secondary" onClick={() => onOpenChange(false)}>
            {t('common.cancel')}
          </Button>
          <Button
            type="submit"
            variant="primary"
            disabled={!name.trim() || matcherList.length === 0 || saveMut.isPending}
          >
            {saveMut.isPending ? t('common.saving') : isEdit ? t('common.save') : t('common.create')}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
