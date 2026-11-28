import { useState, type FormEvent } from 'react';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Pencil, Plus, Trash2, UserPlus, Users } from 'lucide-react';
import {
  addTeamMember,
  createTeam,
  deleteTeam,
  getTeam,
  removeTeamMember,
  updateTeam,
} from '../../client/sdk.gen';
import type { Team, User, TeamList } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { EmptyState } from '../../components/ui/EmptyState';
import { TextInput } from '../../components/ui/Input';
import { Modal } from '../../components/ui/Modal';
import { AppSelect } from '../../components/ui/Select';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { useToast } from '../../components/ui/Toast';
import { unwrap, unwrapVoid } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { ALL_CAPABILITIES, type Capability } from '../../lib/m2Payloads';
import type { UseQueryResult } from '@tanstack/react-query';

function parseCommaList(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

export function AccessTeamsTab({ teamsQuery, users }: { teamsQuery: UseQueryResult<TeamList>; users: User[] }) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [teamDialogOpen, setTeamDialogOpen] = useState(false);
  const [pendingDeleteTeam, setPendingDeleteTeam] = useState<{ id: string; name: string } | null>(null);
  const [pendingRemoveMember, setPendingRemoveMember] = useState<{ userId: string; username: string } | null>(null);
  // Team form
  const [editingTeamId, setEditingTeamId] = useState('');
  const [teamName, setTeamName] = useState('');
  const [teamDesc, setTeamDesc] = useState('');
  const [teamRole, setTeamRole] = useState<'member' | 'admin'>('member');
  const [teamExtGroups, setTeamExtGroups] = useState('');
  const [teamCapabilities, setTeamCapabilities] = useState<Capability[]>([]);
  const [selectedTeamId, setSelectedTeamId] = useState('');
  const [addMemberUserId, setAddMemberUserId] = useState('');

  const teamDetailQuery = useQuery({
    queryKey: ['teams', selectedTeamId],
    enabled: Boolean(selectedTeamId),
    queryFn: async () => unwrap(await getTeam({ path: { id: selectedTeamId } })),
  });
  const resetTeamForm = () => {
    setEditingTeamId('');
    setTeamName('');
    setTeamDesc('');
    setTeamRole('member');
    setTeamExtGroups('');
    setTeamCapabilities([]);
  };

  const openEditTeam = (team: Team) => {
    setEditingTeamId(team.id);
    setTeamName(team.name);
    setTeamDesc(team.description ?? '');
    setTeamRole(team.role);
    setTeamExtGroups((team.externalGroups ?? []).join(', '));
    const validCaps = (team.capabilities ?? []).filter((c): c is Capability =>
      (ALL_CAPABILITIES as readonly string[]).includes(c),
    );
    setTeamCapabilities(validCaps);
    setTeamDialogOpen(true);
  };

  const toggleTeamCapability = (cap: Capability) => {
    setTeamCapabilities((prev) =>
      prev.includes(cap) ? prev.filter((item) => item !== cap) : [...prev, cap],
    );
  };
  const saveTeamMut = useMutation({
    mutationFn: async () => {
      const ext = parseCommaList(teamExtGroups);
      const caps = teamRole === 'admin' ? [] : teamCapabilities;
      if (editingTeamId) {
        return unwrap(
          await updateTeam({
            path: { id: editingTeamId },
            body: {
              name: teamName.trim(),
              description: teamDesc.trim(),
              role: teamRole,
              externalGroups: ext,
              capabilities: caps,
            },
          }),
        );
      }
      return unwrap(
        await createTeam({
          body: {
            name: teamName.trim(),
            description: teamDesc.trim() || undefined,
            role: teamRole,
            externalGroups: ext,
            capabilities: caps.length > 0 ? caps : undefined,
          },
        }),
      );
    },
    onSuccess: () => {
      const wasEdit = Boolean(editingTeamId);
      resetTeamForm();
      setTeamDialogOpen(false);
      toast.success(wasEdit ? t('toast.saved') : t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['teams'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteTeamMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteTeam({ path: { id } })),
    onSuccess: (_, id) => {
      setPendingDeleteTeam(null);
      if (selectedTeamId === id) setSelectedTeamId('');
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['teams'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const addMemberMut = useMutation({
    mutationFn: async () =>
      unwrapVoid(await addTeamMember({ path: { id: selectedTeamId, userId: addMemberUserId } })),
    onSuccess: () => {
      setAddMemberUserId('');
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['teams'] });
      void qc.invalidateQueries({ queryKey: ['teams', selectedTeamId] });
    },
    onError: (err) => toast.apiError(err),
  });

  const removeMemberMut = useMutation({
    mutationFn: async (userId: string) =>
      unwrapVoid(await removeTeamMember({ path: { id: selectedTeamId, userId } })),
    onSuccess: () => {
      setPendingRemoveMember(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['teams'] });
      void qc.invalidateQueries({ queryKey: ['teams', selectedTeamId] });
    },
    onError: (err) => toast.apiError(err),
  });

  const teams = teamsQuery.data?.items ?? [];
  const teamMembers = teamDetailQuery.data?.members ?? [];
  const memberIds = new Set(teamMembers.map((m) => m.userId));
  const addableUsers = users.filter((u) => !memberIds.has(u.id));

  return (
    <>
      <Tabs.Content value="teams">
        <div className="max-w-5xl px-6 py-5">
          <div
            className="overflow-hidden rounded-lg border"
            style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
          >
            <div
              className="flex items-center justify-between border-b px-5 py-2.5"
              style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
            >
              <div>
                <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                  <Users className="h-3.5 w-3.5" />
                  {t('access.teams')} ({teams.length})
                </span>
                <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {t('access.teamsHint')}
                </p>
              </div>
              <Button
                size="sm"
                variant="primary"
                onClick={() => {
                  resetTeamForm();
                  setTeamDialogOpen(true);
                }}
              >
                <Plus className="h-3.5 w-3.5" />
                {t('access.createTeam')}
              </Button>
            </div>

            <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {teams.length === 0 ? (
                <EmptyState
                  icon={<Users className="h-4 w-4" />}
                  title={t('access.teamEmpty')}
                  action={
                    <Button
                      size="sm"
                      variant="primary"
                      onClick={() => {
                        resetTeamForm();
                        setTeamDialogOpen(true);
                      }}
                    >
                      <Plus className="h-3.5 w-3.5" />
                      {t('access.createTeam')}
                    </Button>
                  }
                />
              ) : (
                teams.map((tm) => (
                  <div
                    key={tm.id}
                    className="lin-row flex flex-wrap items-center justify-between gap-3 px-5 py-3 text-xs"
                    style={{ borderColor: 'var(--border-subtle)' }}
                  >
                    <div className="min-w-0 space-y-0.5">
                      <div className="flex items-center gap-2">
                        <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                          {tm.name}
                        </span>
                        <StatusBadge tone={tm.role === 'admin' ? 'info' : 'neutral'} dot={false}>
                          {tm.role === 'admin' ? t('access.roleAdmin') : t('access.roleMember')}
                        </StatusBadge>
                        <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {tm.memberCount} {t('access.teamColMembers')}
                        </span>
                      </div>
                      {(tm.externalGroups ?? []).length > 0 && (
                        <div className="truncate font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {(tm.externalGroups ?? []).join(', ')}
                        </div>
                      )}
                      {(tm.capabilities ?? []).length > 0 && (
                        <div className="flex flex-wrap gap-1 pt-1">
                          {(tm.capabilities ?? []).map((cap) => (
                            <span
                              key={cap}
                              className="rounded border px-1.5 py-0.25 font-mono text-[10px]"
                              style={{
                                backgroundColor: 'var(--accent-soft)',
                                borderColor: 'var(--accent-border)',
                                color: 'var(--accent-text)',
                              }}
                            >
                              {cap}
                            </span>
                          ))}
                        </div>
                      )}
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <Button size="sm" variant="secondary" onClick={() => setSelectedTeamId(tm.id)}>
                        <Users className="h-3 w-3" /> {t('access.teamMembers')}
                      </Button>
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() => openEditTeam(tm)}
                        aria-label={t('access.editTeam')}
                        title={t('access.editTeam')}
                      >
                        <Pencil className="h-3 w-3" />
                      </Button>
                      <button
                        type="button"
                        onClick={() => setPendingDeleteTeam({ id: tm.id, name: tm.name })}
                        className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                        style={{ color: 'var(--text-muted)' }}
                        title={t('common.delete')}
                        aria-label={t('common.delete')}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                ))
              )}
            </div>
          </div>
        </div>
      </Tabs.Content>

      {/* Create / Edit Team Modal */}
      <Modal
        open={teamDialogOpen}
        onOpenChange={(open) => {
          setTeamDialogOpen(open);
          if (!open) resetTeamForm();
        }}
        title={editingTeamId ? t('access.editTeam') : t('access.createTeam')}
        size="lg"
      >
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            if (!teamName.trim()) return;
            saveTeamMut.mutate();
          }}
          className="space-y-3.5"
        >
          <TextInput label={t('access.teamName')} value={teamName} onChange={setTeamName} required placeholder={t('access.teamNamePlaceholder')} />
          <TextInput label={t('access.teamDesc')} value={teamDesc} onChange={setTeamDesc} placeholder={t('access.teamDescPlaceholder')} />
          <AppSelect
            label={t('access.teamRole')}
            value={teamRole}
            onValueChange={(v) => {
              if (v === 'member' || v === 'admin') setTeamRole(v);
            }}
            options={[
              { value: 'member', label: t('access.roleMember') },
              { value: 'admin', label: t('access.roleAdmin') },
            ]}
          />
          <TextInput label={t('access.teamExtGroups')} value={teamExtGroups} onChange={setTeamExtGroups} placeholder={t('access.teamExtGroupsPlaceholder')} />

          {/* Delegated Governance Capabilities */}
          <div
            className="space-y-2 rounded-lg border p-3"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
            }}
          >
            <div>
              <div className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                {t('cap.sectionTitle')}
              </div>
              <p className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {teamRole === 'admin' ? t('cap.adminAllNote') : t('cap.sectionHint')}
              </p>
            </div>
            <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
              {ALL_CAPABILITIES.map((cap) => {
                const active = teamRole === 'admin' || teamCapabilities.includes(cap);
                return (
                  <button
                    key={cap}
                    type="button"
                    disabled={teamRole === 'admin'}
                    aria-pressed={active}
                    onClick={() => toggleTeamCapability(cap)}
                    className="flex cursor-pointer items-start gap-2 rounded-md border px-2.5 py-2 text-left transition-colors disabled:cursor-not-allowed disabled:opacity-65"
                    style={{
                      borderColor: active ? 'var(--accent)' : 'var(--border-subtle)',
                      backgroundColor: active ? 'var(--accent-soft)' : 'var(--bg-surface)',
                    }}
                  >
                    <span
                      className="mt-0.5 flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded border text-[9px] font-bold"
                      style={{
                        borderColor: active ? 'var(--accent)' : 'var(--border-strong)',
                        backgroundColor: active ? 'var(--accent)' : 'transparent',
                        color: active ? '#ffffff' : 'transparent',
                      }}
                    >
                      ✓
                    </span>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                          {t(`cap.${cap}.label`)}
                        </span>
                        <span
                          className="font-mono text-[10px]"
                          style={{ color: active ? 'var(--accent-text)' : 'var(--text-muted)' }}
                        >
                          {cap}
                        </span>
                      </div>
                      <p className="mt-0.5 text-[10px] leading-snug" style={{ color: 'var(--text-muted)' }}>
                        {t(`cap.${cap}.desc`)}
                      </p>
                    </div>
                  </button>
                );
              })}
            </div>
          </div>
          {saveTeamMut.isError && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {saveTeamMut.error.message}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setTeamDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={saveTeamMut.isPending}>
              {editingTeamId ? t('access.teamSaveBtn') : t('access.teamAddBtn')}
            </Button>
          </div>
        </form>
      </Modal>

      {/* Team Members Modal */}
      <Modal
        open={Boolean(selectedTeamId)}
        onOpenChange={(o) => {
          if (!o) setSelectedTeamId('');
        }}
        title={t('access.teamMembersTitle', { team: teamDetailQuery.data?.name ?? '' })}
        size="md"
      >
        <div className="space-y-3.5">
          <div className="flex items-end gap-2">
            <div className="flex-1">
              <AppSelect
                searchable
                value={addMemberUserId}
                onValueChange={setAddMemberUserId}
                placeholder={t('access.teamSelectUser')}
                options={addableUsers.map((u) => ({
                  value: u.id,
                  label: u.username,
                  description: u.displayName || u.role,
                }))}
              />
            </div>
            <Button size="sm" variant="primary" disabled={!addMemberUserId || addMemberMut.isPending} onClick={() => addMemberMut.mutate()}>
              <UserPlus className="h-3.5 w-3.5" /> {t('access.teamAddMember')}
            </Button>
          </div>
          <div className="divide-y rounded-md border" style={{ borderColor: 'var(--border-subtle)' }}>
            {teamMembers.length === 0 ? (
              <div className="px-4 py-6 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('access.teamNoMembers')}
              </div>
            ) : (
              teamMembers.map((m) => (
                <div key={m.userId} className="flex items-center justify-between px-3 py-2 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                  <div className="flex items-center gap-2">
                    <span className="font-medium" style={{ color: 'var(--text-primary)' }}>{m.username}</span>
                    <span className="rounded border px-1.5 py-0.5 text-[10px]" style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}>
                      {m.source}
                    </span>
                  </div>
                  <button
                    type="button"
                    onClick={() => setPendingRemoveMember({ userId: m.userId, username: m.username })}
                    className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)]"
                    style={{ color: 'var(--text-muted)' }}
                    title={t('common.delete')}
                    aria-label={t('common.delete')}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))
            )}
          </div>
        </div>
      </Modal>

      <ConfirmDialog
        open={Boolean(pendingDeleteTeam)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteTeam(null);
        }}
        title={t('confirm.deleteTeamTitle')}
        description={t('confirm.deleteTeamDesc')}
        targetName={pendingDeleteTeam?.name}
        confirmLabel={t('common.delete')}
        loading={deleteTeamMut.isPending}
        onConfirm={() => {
          if (pendingDeleteTeam) deleteTeamMut.mutate(pendingDeleteTeam.id);
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingRemoveMember)}
        onOpenChange={(open) => {
          if (!open) setPendingRemoveMember(null);
        }}
        title={t('confirm.removeMemberTitle')}
        description={t('confirm.removeMemberDesc')}
        targetName={pendingRemoveMember?.username}
        confirmLabel={t('common.confirm')}
        loading={removeMemberMut.isPending}
        onConfirm={() => {
          if (pendingRemoveMember) removeMemberMut.mutate(pendingRemoveMember.userId);
        }}
      />
    </>
  );
}
