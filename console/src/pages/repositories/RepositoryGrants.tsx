import { repositorySection } from './RepositoryPanel';
import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Filter, Info, Shield, Trash2, User as UserIcon, Users } from 'lucide-react';
import {
  deleteRepositoryGrant,
  listContentSelectors,
  listRepositoryGrants,
  listTeams,
  upsertRepositoryGrant,
} from '../../client/sdk.gen';
import type { ContentSelector, Team, User, UserList } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { TextInput } from '../../components/ui/Input';
import { AppSelect } from '../../components/ui/Select';
import { useToast } from '../../components/ui/Toast';
import { formatDate, unwrap, unwrapVoid } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { buildUpsertGrantBody } from '../../lib/m2Payloads';
import type { UseQueryResult } from '@tanstack/react-query';

export function useRepositoryGrants({ id, active, isAdmin, canManageSelectors, usersQuery }: {
  id: string;
  active: boolean;
  isAdmin: boolean;
  canManageSelectors: boolean;
  usersQuery: UseQueryResult<UserList>;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [pendingDeleteGrant, setPendingDeleteGrant] = useState<{ id: string; label: string } | null>(null);
  const [grantSubjectType, setGrantSubjectType] = useState<'user' | 'team'>('user');
  const [grantTargetId, setGrantTargetId] = useState('');
  const [grantPermission, setGrantPermission] = useState<'read' | 'write' | 'admin'>('read');
  const [grantPathPrefix, setGrantPathPrefix] = useState('');
  const [grantSelectorId, setGrantSelectorId] = useState('__none__');

  const grantsQuery = useQuery({
    queryKey: ['repository', id, 'grants'],
    enabled: active && Boolean(id),
    queryFn: async () => unwrap(await listRepositoryGrants({ path: { id } })),
  });

  const teamsQuery = useQuery({
    queryKey: ['teams'],
    enabled: active && isAdmin,
    queryFn: async () => unwrap(await listTeams()),
  });

  const contentSelectorsQuery = useQuery({
    queryKey: ['security', 'content-selectors'],
    enabled: active && canManageSelectors,
    retry: false,
    queryFn: async () => unwrap(await listContentSelectors()),
  });

  const userById = useMemo(() => {
    const map = new Map<string, User>();
    for (const u of usersQuery.data?.items ?? []) {
      map.set(u.id, u);
    }
    return map;
  }, [usersQuery.data]);

  const teamById = useMemo(() => {
    const map = new Map<string, Team>();
    for (const team of teamsQuery.data?.items ?? []) {
      map.set(team.id, team);
    }
    return map;
  }, [teamsQuery.data]);

  const selectorById = useMemo(() => {
    const map = new Map<string, ContentSelector>();
    for (const sel of contentSelectorsQuery.data?.items ?? []) {
      map.set(sel.id, sel);
    }
    return map;
  }, [contentSelectorsQuery.data]);

  const upsertGrantMut = useMutation({
    mutationFn: async () => {
      const body = buildUpsertGrantBody({
        subjectType: grantSubjectType,
        targetId: grantTargetId,
        permission: grantPermission,
        pathPrefix: grantPathPrefix,
        selectorId: grantSelectorId,
      });
      return unwrap(await upsertRepositoryGrant({ path: { id }, body }));
    },
    onSuccess: () => {
      setGrantTargetId('');
      setGrantPermission('read');
      setGrantPathPrefix('');
      setGrantSelectorId('__none__');
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['repository', id, 'grants'] });
      void qc.invalidateQueries({ queryKey: ['repository', id] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteGrantMut = useMutation({
    mutationFn: async (grantId: string) =>
      unwrapVoid(await deleteRepositoryGrant({ path: { id, grantId } })),
    onSuccess: () => {
      setPendingDeleteGrant(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['repository', id, 'grants'] });
    },
    onError: (err) => toast.apiError(err),
  });

  return {
    grantSubjectType, setGrantSubjectType, grantTargetId, setGrantTargetId,
    grantPermission, setGrantPermission, grantPathPrefix, setGrantPathPrefix,
    grantSelectorId, setGrantSelectorId, pendingDeleteGrant, setPendingDeleteGrant,
    usersQuery, teamsQuery, contentSelectorsQuery, grantsQuery, userById, teamById,
    selectorById, upsertGrantMut, deleteGrantMut,
  };
}

type RepositoryGrantsState = ReturnType<typeof useRepositoryGrants>;

export function RepositoryGrants({ model, isAdmin, canManageSelectors }: {
  model: RepositoryGrantsState;
  isAdmin: boolean;
  canManageSelectors: boolean;
}) {
  const { t } = useI18n();
  const {
    grantSubjectType, setGrantSubjectType, grantTargetId, setGrantTargetId,
    grantPermission, setGrantPermission, grantPathPrefix, setGrantPathPrefix,
    grantSelectorId, setGrantSelectorId, setPendingDeleteGrant,
    usersQuery, teamsQuery, contentSelectorsQuery, grantsQuery, userById, teamById,
    selectorById, upsertGrantMut, deleteGrantMut,
  } = model;
  const selectors = contentSelectorsQuery.data?.items ?? [];
  const noSelectors = canManageSelectors && contentSelectorsQuery.isSuccess && selectors.length === 0;
  return (
    <section className={repositorySection}>
      <div>
        <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
          <Shield className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
          {t('repoDetail.grantsTitle')}
        </div>
        <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('repoDetail.grantsHint')}
        </p>
      </div>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (!grantTargetId.trim()) return;
          upsertGrantMut.mutate();
        }}
        className="space-y-2.5"
      >
        <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2 lg:grid-cols-12">
          <AppSelect
            label={t('repoDetail.grantsSubjectType')}
            value={grantSubjectType}
            onValueChange={(v) => {
              if (v === 'user' || v === 'team') {
                setGrantSubjectType(v);
                setGrantTargetId('');
              }
            }}
            options={[
              { value: 'user', label: t('repoDetail.grantsTypeUser') },
              { value: 'team', label: t('repoDetail.grantsTypeTeam') },
            ]}
            className="min-w-0 lg:col-span-2"
          />
          {isAdmin ? (
            <AppSelect
              searchable
              label={grantSubjectType === 'team' ? t('repoDetail.grantsTeam') : t('repoDetail.grantsUser')}
              value={grantTargetId}
              onValueChange={setGrantTargetId}
              placeholder={
                grantSubjectType === 'team'
                  ? t('repoDetail.grantsSelectTeam')
                  : t('repoDetail.grantsSelectUser')
              }
              options={
                grantSubjectType === 'team'
                  ? (teamsQuery.data?.items ?? []).map((team) => ({
                      value: team.id,
                      label: team.name,
                      description: `${team.role.toUpperCase()} · ${team.memberCount}`,
                    }))
                  : (usersQuery.data?.items ?? []).map((u) => ({
                      value: u.id,
                      label: u.username,
                      description: u.displayName || u.role,
                    }))
              }
              className="min-w-0 lg:col-span-4"
            />
          ) : (
            <TextInput
              label={grantSubjectType === 'team' ? t('repoDetail.grantsTeam') : t('repoDetail.grantsUser')}
              value={grantTargetId}
              onChange={setGrantTargetId}
              placeholder={t('repoDetail.grantsTargetIdPlaceholder')}
              className="min-w-0 lg:col-span-4"
            />
          )}
          <AppSelect
            label={t('repoDetail.grantsPermission')}
            value={grantPermission}
            onValueChange={(v) => {
              if (v === 'read' || v === 'write' || v === 'admin') {
                setGrantPermission(v);
                if (v === 'admin') {
                  setGrantPathPrefix('');
                  setGrantSelectorId('__none__');
                }
              }
            }}
            options={[
              { value: 'read', label: t('repoDetail.grantsPermRead') },
              { value: 'write', label: t('repoDetail.grantsPermWrite') },
              { value: 'admin', label: t('repoDetail.grantsPermAdmin') },
            ]}
            className="min-w-0 lg:col-span-2"
          />
          <TextInput
            label={t('repoDetail.grantsScope')}
            value={grantPathPrefix}
            onChange={setGrantPathPrefix}
            disabled={grantPermission === 'admin'}
            placeholder={
              grantPermission === 'admin'
                ? t('repoDetail.grantsScopeAdminNote')
                : t('repoDetail.grantsScopePlaceholder')
            }
            className="min-w-0 lg:col-span-4"
          />

        </div>

        {/* Optional Content Selector binding (read / write only) */}
        <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-[minmax(0,24rem)_minmax(0,1fr)_auto]">
          <div className="min-w-0">
            {canManageSelectors && !contentSelectorsQuery.isError ? (
              <AppSelect
                label={t('repoDetail.grantsSelector')}
                value={grantSelectorId}
                disabled={grantPermission === 'admin' || contentSelectorsQuery.isPending || noSelectors}
                onValueChange={setGrantSelectorId}
                options={[
                  { value: '__none__', label: t('repoDetail.grantsSelectorNone') },
                  ...selectors.map((sel) => ({
                    value: sel.id,
                    label: sel.name,
                    description: sel.expression,
                  })),
                ]}
              />
            ) : (
              <TextInput
                label={t('repoDetail.grantsSelector')}
                value={grantSelectorId === '__none__' ? '' : grantSelectorId}
                disabled={grantPermission === 'admin'}
                onChange={(val) => setGrantSelectorId(val.trim() || '__none__')}
                placeholder={
                  grantPermission === 'admin'
                    ? t('repoDetail.grantsScopeAdminNote')
                    : t('repoDetail.grantsSelectorPlaceholder')
                }
              />
            )}
          </div>
          {grantPermission !== 'admin' && grantPathPrefix.trim() !== '' && grantSelectorId !== '__none__' ? (
              <div
                className="flex items-start gap-1.5 rounded-md border px-2.5 py-2 text-[11px]"
                style={{
                  backgroundColor: 'var(--status-info-bg)',
                  borderColor: 'var(--status-info-border)',
                  color: 'var(--status-info-text)',
                }}
              >
                <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                <span>{t('repoDetail.grantsBothScopeNote')}</span>
              </div>
            ) : <div className="hidden sm:block" />}
          <div className="shrink-0 sm:justify-self-end">
            <Button
              type="submit"
              variant="primary"
              disabled={!grantTargetId.trim() || upsertGrantMut.isPending}
              className="w-full sm:w-auto"
            >
              {upsertGrantMut.isPending ? t('common.saving') : t('repoDetail.grantsAdd')}
            </Button>
          </div>
        </div>
      </form>

      {upsertGrantMut.isError && (
        <div
          className="rounded-md border px-2.5 py-2 text-xs"
          style={{
            borderColor: 'var(--status-danger-border)',
            backgroundColor: 'var(--status-danger-bg)',
            color: 'var(--status-danger-text)',
          }}
        >
          {upsertGrantMut.error.message}
        </div>
      )}

      <div className="lin-records overflow-x-auto rounded-lg border" style={{ borderColor: 'var(--border-subtle)' }}>
        <table className="w-full text-left text-[13px]">
          <thead
            className="border-b text-[11px] font-medium uppercase tracking-wider"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-muted)',
            }}
          >
            <tr>
              <th className="whitespace-nowrap px-4 py-2">{t('repoDetail.grantsColUser')}</th>
              <th className="whitespace-nowrap px-4 py-2">{t('repoDetail.grantsColScope')}</th>
              <th className="whitespace-nowrap px-4 py-2">{t('repoDetail.grantsColPermission')}</th>
              <th className="whitespace-nowrap px-4 py-2">{t('repoDetail.grantsColGrantedAt')}</th>
              <th className="whitespace-nowrap px-4 py-2 text-right">{t('repos.colActions')}</th>
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(grantsQuery.data?.items ?? []).length === 0 ? (
              <tr>
                <td colSpan={5} className="px-4 py-6 text-center" style={{ color: 'var(--text-muted)' }}>
                  {t('repoDetail.grantsEmpty')}
                </td>
              </tr>
            ) : (
              (grantsQuery.data?.items ?? []).map((g) => {
                const isTeamGrant = Boolean(g.teamId);
                const team = g.teamId ? teamById.get(g.teamId) : undefined;
                const user = g.userId ? userById.get(g.userId) : undefined;
                const permDot =
                  g.permission === 'admin'
                    ? 'var(--accent)'
                    : g.permission === 'write'
                      ? 'var(--status-warning-base)'
                      : 'var(--status-success-base)';
                return (
                  <tr key={g.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                    <td className="px-4 py-2.5">
                      <div className="flex items-center gap-2">
                        <span
                          className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded border px-1.5 py-0.5 text-[10px] font-medium uppercase"
                          style={{
                            backgroundColor: 'var(--bg-subtle)',
                            borderColor: 'var(--border-subtle)',
                            color: 'var(--text-muted)',
                          }}
                        >
                          {isTeamGrant ? (
                            <Users className="h-2.5 w-2.5" />
                          ) : (
                            <UserIcon className="h-2.5 w-2.5" />
                          )}
                          {isTeamGrant
                            ? t('repoDetail.grantsTypeTeam')
                            : t('repoDetail.grantsTypeUser')}
                        </span>
                        <div className="min-w-0">
                          <div className="font-medium" style={{ color: 'var(--text-primary)' }}>
                            {isTeamGrant
                              ? (team?.name ?? g.teamId)
                              : (user?.username ?? g.userId)}
                          </div>
                          {!isTeamGrant && user?.displayName && (
                            <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              {user.displayName}
                            </div>
                          )}
                          {isTeamGrant && team?.description && (
                            <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              {team.description}
                            </div>
                          )}
                        </div>
                      </div>
                    </td>
                    <td data-label={t('repoDetail.grantsColScope')} className="px-4 py-2.5">
                      {g.pathPrefix || g.selectorId ? (
                        <div className="flex flex-wrap items-center gap-1.5">
                          {g.pathPrefix && (
                            <code
                              className="rounded border px-1.5 py-0.5 font-mono text-[11px]"
                              style={{
                                backgroundColor: 'var(--bg-subtle)',
                                borderColor: 'var(--border-subtle)',
                                color: 'var(--text-primary)',
                              }}
                            >
                              {g.pathPrefix}
                            </code>
                          )}
                          {g.selectorId && (
                            <span
                              title={selectorById.get(g.selectorId)?.expression ?? g.selectorId}
                              className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] font-medium"
                              style={{
                                backgroundColor: 'var(--status-info-bg)',
                                borderColor: 'var(--status-info-border)',
                                color: 'var(--status-info-text)',
                              }}
                            >
                              <Filter className="h-2.5 w-2.5 shrink-0" />
                              <span>
                                {selectorById.get(g.selectorId)?.name ??
                                  `${t('repoDetail.grantsSelectorBadge')}:${g.selectorId.slice(0, 8)}`}
                              </span>
                            </span>
                          )}
                        </div>
                      ) : (
                        <span style={{ color: 'var(--text-muted)' }}>
                          {t('repoDetail.grantsScopeWhole')}
                        </span>
                      )}
                    </td>
                    <td data-label={t('repoDetail.grantsColPermission')} className="px-4 py-2.5">
                      <span
                        className="inline-flex items-center gap-1.5 font-medium uppercase"
                        style={{ color: 'var(--text-secondary)' }}
                      >
                        <span
                          className="h-1.5 w-1.5 rounded-full"
                          style={{ backgroundColor: permDot }}
                        />
                        {g.permission}
                      </span>
                    </td>
                    <td data-label={t('repoDetail.grantsColGrantedAt')} className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                      {formatDate(g.createdAt)}
                    </td>
                    <td className="px-4 py-2.5 text-right">
                      <button
                        type="button"
                        disabled={deleteGrantMut.isPending}
                        onClick={() =>
                          setPendingDeleteGrant({
                            id: g.id,
                            label: isTeamGrant
                              ? (team?.name ?? g.teamId ?? g.id)
                              : (user?.username ?? g.userId ?? g.id),
                          })
                        }
                        className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)] disabled:opacity-45"
                        style={{ color: 'var(--text-muted)' }}
                        title={t('common.delete')}
                        aria-label={t('common.delete')}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>
    </section>
  );
}

export function DeleteRepositoryGrantDialog({ model }: { model: RepositoryGrantsState }) {
  const { t } = useI18n();
  const { pendingDeleteGrant, setPendingDeleteGrant, deleteGrantMut } = model;
  return (
    <ConfirmDialog
      open={Boolean(pendingDeleteGrant)}
      onOpenChange={(open) => {
        if (!open) setPendingDeleteGrant(null);
      }}
      title={t('confirm.deleteGrantTitle')}
      description={t('confirm.deleteGrantDesc')}
      targetName={pendingDeleteGrant?.label}
      confirmLabel={t('common.delete')}
      loading={deleteGrantMut.isPending}
      onConfirm={() => {
        if (pendingDeleteGrant) deleteGrantMut.mutate(pendingDeleteGrant.id);
      }}
    />
  );
}
