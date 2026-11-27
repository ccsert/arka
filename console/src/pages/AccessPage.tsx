import { useState, type FormEvent } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { KeyRound, Lock, Pencil, Plus, Trash2, User, UserPlus, Users, X } from 'lucide-react';
import {
  addTeamMember,
  createMyToken,
  createTeam,
  createUser,
  deleteTeam,
  getTeam,
  listMyTokens,
  listTeams,
  listUsers,
  removeTeamMember,
  revokeToken,
  updateTeam,
} from '../client/sdk.gen';
import type { Team } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { TextInput } from '../components/ui/Input';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { useToast } from '../components/ui/Toast';
import { formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';

function parseCommaList(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

export function AccessPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const toast = useToast();
  const qc = useQueryClient();
  const isAdmin = principal?.role === 'admin';

  const [tokenDialogOpen, setTokenDialogOpen] = useState(false);
  const [teamDialogOpen, setTeamDialogOpen] = useState(false);
  const [userDialogOpen, setUserDialogOpen] = useState(false);
  const [pendingRevokeToken, setPendingRevokeToken] = useState<{ id: string; name: string } | null>(null);
  const [pendingDeleteTeam, setPendingDeleteTeam] = useState<{ id: string; name: string } | null>(null);
  const [pendingRemoveMember, setPendingRemoveMember] = useState<{ userId: string; username: string } | null>(null);

  const [tokenName, setTokenName] = useState('');
  const [expiresInDays, setExpiresInDays] = useState(90);
  const [newPlaintext, setNewPlaintext] = useState('');

  const [editingTeamId, setEditingTeamId] = useState('');
  const [teamName, setTeamName] = useState('');
  const [teamDesc, setTeamDesc] = useState('');
  const [teamRole, setTeamRole] = useState<'member' | 'admin'>('member');
  const [teamExtGroups, setTeamExtGroups] = useState('');
  const [selectedTeamId, setSelectedTeamId] = useState('');
  const [addMemberUserId, setAddMemberUserId] = useState('');

  const [newUsername, setNewUsername] = useState('');
  const [newDisplayName, setNewDisplayName] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [newRole, setNewRole] = useState<'member' | 'admin'>('member');

  const tokensQuery = useQuery({
    queryKey: ['tokens'],
    queryFn: async () => unwrap(await listMyTokens()),
  });

  const usersQuery = useQuery({
    queryKey: ['users'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listUsers()),
  });

  const teamsQuery = useQuery({
    queryKey: ['teams'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listTeams()),
  });

  const teamDetailQuery = useQuery({
    queryKey: ['teams', selectedTeamId],
    enabled: isAdmin && Boolean(selectedTeamId),
    queryFn: async () => unwrap(await getTeam({ path: { id: selectedTeamId } })),
  });

  const createTokMut = useMutation({
    mutationFn: async () =>
      unwrap(await createMyToken({ body: { name: tokenName.trim(), expiresInDays } })),
    onSuccess: (res) => {
      setTokenName('');
      setNewPlaintext(res.plaintext);
      setTokenDialogOpen(false);
      toast.success(t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['tokens'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const revokeMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await revokeToken({ path: { id } })),
    onSuccess: () => {
      setPendingRevokeToken(null);
      toast.success(t('toast.revoked'));
      void qc.invalidateQueries({ queryKey: ['tokens'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const resetTeamForm = () => {
    setEditingTeamId('');
    setTeamName('');
    setTeamDesc('');
    setTeamRole('member');
    setTeamExtGroups('');
  };

  const openEditTeam = (team: Team) => {
    setEditingTeamId(team.id);
    setTeamName(team.name);
    setTeamDesc(team.description ?? '');
    setTeamRole(team.role);
    setTeamExtGroups((team.externalGroups ?? []).join(', '));
    setTeamDialogOpen(true);
  };

  const saveTeamMut = useMutation({
    mutationFn: async () => {
      const ext = parseCommaList(teamExtGroups);
      if (editingTeamId) {
        return unwrap(
          await updateTeam({
            path: { id: editingTeamId },
            body: {
              name: teamName.trim(),
              description: teamDesc.trim(),
              role: teamRole,
              externalGroups: ext,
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

  const createUserMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createUser({
          body: {
            username: newUsername.trim(),
            displayName: newDisplayName.trim() || undefined,
            password: newPassword,
            role: newRole,
          },
        }),
      ),
    onSuccess: () => {
      setNewUsername('');
      setNewDisplayName('');
      setNewPassword('');
      setNewRole('member');
      setUserDialogOpen(false);
      toast.success(t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['users'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const tokens = tokensQuery.data?.items ?? [];
  const teams = teamsQuery.data?.items ?? [];
  const users = usersQuery.data?.items ?? [];
  const teamMembers = teamDetailQuery.data?.members ?? [];
  const memberIds = new Set(teamMembers.map((m) => m.userId));
  const addableUsers = users.filter((u) => !memberIds.has(u.id));

  return (
    <div>
      <div className="border-b px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
        <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
          {t('access.title')}
        </h1>
        <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('access.subtitle')}
        </p>
      </div>

      <Tabs.Root defaultValue="tokens">
        <Tabs.List
          className="flex flex-wrap gap-1 border-b px-6"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <AccessTab value="tokens">
            {t('access.myTokens')} ({tokens.length})
          </AccessTab>
          {isAdmin && (
            <AccessTab value="teams">
              {t('access.tabTeams')} ({teams.length})
            </AccessTab>
          )}
          {isAdmin && (
            <AccessTab value="users">
              {t('access.users')} ({users.length})
            </AccessTab>
          )}
        </Tabs.List>

        {/* Tab 1: API Tokens */}
        <Tabs.Content value="tokens">
          <div className="flex items-center justify-between border-b px-6 py-2.5" style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}>
            <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              <KeyRound className="h-3.5 w-3.5" />
              {t('access.myTokens')} ({tokens.length})
            </span>
            <Dialog.Root open={tokenDialogOpen} onOpenChange={setTokenDialogOpen}>
              <Dialog.Trigger asChild>
                <Button size="sm" variant="primary">
                  <Plus className="h-3.5 w-3.5" />
                  {t('access.createToken')}
                </Button>
              </Dialog.Trigger>
              <AccessModal title={t('access.createToken')}>
                <form
                  onSubmit={(e: FormEvent) => {
                    e.preventDefault();
                    if (!tokenName.trim()) return;
                    createTokMut.mutate();
                  }}
                  className="space-y-3.5"
                >
                  <TextInput label="Name" value={tokenName} onChange={setTokenName} required placeholder={t('access.tokenPlaceholder')} />
                  <NumberInput label="Expires (days)" value={expiresInDays} onChange={setExpiresInDays} min={1} max={365} unit="d" />
                  {createTokMut.isError && (
                    <div className="text-xs text-rose-600 dark:text-rose-400">{createTokMut.error.message}</div>
                  )}
                  <div className="flex justify-end gap-2 pt-1">
                    <Dialog.Close asChild>
                      <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                    </Dialog.Close>
                    <Button type="submit" variant="primary" disabled={createTokMut.isPending}>
                      {t('access.generate')}
                    </Button>
                  </div>
                </form>
              </AccessModal>
            </Dialog.Root>
          </div>

          {newPlaintext && (
            <div
              className="flex flex-wrap items-center justify-between gap-2 border-b px-6 py-3 text-xs"
              style={{ backgroundColor: 'var(--accent-soft)', borderColor: 'var(--border-subtle)' }}
            >
              <div className="min-w-0 space-y-0.5">
                <div className="font-medium" style={{ color: 'var(--text-primary)' }}>{t('access.copyNotice')}</div>
                <div className="break-all font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>{newPlaintext}</div>
              </div>
              <div className="flex items-center gap-1.5">
                <CopyButton value={newPlaintext} label={t('common.copy')} />
                <button type="button" onClick={() => setNewPlaintext('')} className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]">
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          )}

          <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {tokens.length === 0 ? (
              <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>—</div>
            ) : (
              tokens.map((tok) => (
                <div key={tok.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                  <div className="flex items-center gap-2.5">
                    <span className="font-medium" style={{ color: 'var(--text-primary)' }}>{tok.name}</span>
                    <span className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[11px]" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-muted)' }}>
                      {tok.tokenPrefix}…
                      <CopyButton value={tok.tokenPrefix} />
                    </span>
                  </div>
                  <div className="flex items-center gap-3 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    <span className="tabular-nums">{formatDate(tok.createdAt)}</span>
                    <button
                      type="button"
                      onClick={() => setPendingRevokeToken({ id: tok.id, name: tok.name })}
                      className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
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
        </Tabs.Content>

        {/* Tab 2: Teams */}
        {isAdmin && (
          <Tabs.Content value="teams">
            <div className="flex items-center justify-between border-b px-6 py-2.5" style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}>
              <div>
                <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                  <Users className="h-3.5 w-3.5" />
                  {t('access.teams')} ({teams.length})
                </span>
                <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('access.teamsHint')}</p>
              </div>
              <Dialog.Root
                open={teamDialogOpen}
                onOpenChange={(open) => {
                  setTeamDialogOpen(open);
                  if (!open) resetTeamForm();
                }}
              >
                <Dialog.Trigger asChild>
                  <Button size="sm" variant="primary" onClick={() => resetTeamForm()}>
                    <Plus className="h-3.5 w-3.5" />
                    {t('access.createTeam')}
                  </Button>
                </Dialog.Trigger>
                <AccessModal title={editingTeamId ? t('access.editTeam') : t('access.createTeam')}>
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
                    {saveTeamMut.isError && (
                      <div className="text-xs text-rose-600 dark:text-rose-400">{saveTeamMut.error.message}</div>
                    )}
                    <div className="flex justify-end gap-2 pt-1">
                      <Dialog.Close asChild>
                        <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                      </Dialog.Close>
                      <Button type="submit" variant="primary" disabled={saveTeamMut.isPending}>
                        {editingTeamId ? t('access.teamSaveBtn') : t('access.teamAddBtn')}
                      </Button>
                    </div>
                  </form>
                </AccessModal>
              </Dialog.Root>
            </div>

            <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {teams.length === 0 ? (
                <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('access.teamEmpty')}
                </div>
              ) : (
                teams.map((tm) => (
                  <div key={tm.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                    <div className="min-w-0 space-y-0.5">
                      <div className="flex items-center gap-2">
                        <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>{tm.name}</span>
                        <span className="rounded border px-1.5 py-0.5 text-[10px]" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}>
                          {tm.role}
                        </span>
                        <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {tm.memberCount} {t('access.teamColMembers')}
                        </span>
                      </div>
                      {(tm.externalGroups ?? []).length > 0 && (
                        <div className="truncate font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {(tm.externalGroups ?? []).join(', ')}
                        </div>
                      )}
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <Button size="sm" variant="secondary" onClick={() => setSelectedTeamId(tm.id)}>
                        <Users className="h-3 w-3" /> {t('access.teamMembers')}
                      </Button>
                      <Button size="sm" variant="secondary" onClick={() => openEditTeam(tm)}>
                        <Pencil className="h-3 w-3" />
                      </Button>
                      <button
                        type="button"
                        onClick={() => setPendingDeleteTeam({ id: tm.id, name: tm.name })}
                        className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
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

            {/* Team Members Modal */}
            <Dialog.Root open={Boolean(selectedTeamId)} onOpenChange={(o) => !o && setSelectedTeamId('')}>
              <AccessModal title={t('access.teamMembersTitle', { team: teamDetailQuery.data?.name ?? '' })}>
                <div className="space-y-3.5">
                  <div className="flex items-end gap-2">
                    <div className="flex-1">
                      <AppSelect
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
                            className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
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
              </AccessModal>
            </Dialog.Root>
          </Tabs.Content>
        )}

        {/* Tab 3: Platform Users */}
        {isAdmin && (
          <Tabs.Content value="users">
            <div className="flex items-center justify-between border-b px-6 py-2.5" style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}>
              <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                <User className="h-3.5 w-3.5" />
                {t('access.users')} ({users.length})
              </span>
              <Dialog.Root open={userDialogOpen} onOpenChange={setUserDialogOpen}>
                <Dialog.Trigger asChild>
                  <Button size="sm" variant="primary">
                    <Plus className="h-3.5 w-3.5" />
                    {t('access.createUser')}
                  </Button>
                </Dialog.Trigger>
                <AccessModal title={t('access.createUser')}>
                  <form
                    onSubmit={(e: FormEvent) => {
                      e.preventDefault();
                      createUserMut.mutate();
                    }}
                    className="space-y-3.5"
                  >
                    <TextInput label={t('access.username')} value={newUsername} onChange={setNewUsername} required placeholder={t('access.usernamePlaceholder')} leftIcon={<User className="h-3.5 w-3.5" />} />
                    <TextInput label={t('access.displayName')} value={newDisplayName} onChange={setNewDisplayName} placeholder={t('access.displayNamePlaceholder')} />
                    <TextInput label={t('access.password')} type="password" value={newPassword} onChange={setNewPassword} required placeholder={t('access.passwordPlaceholder')} leftIcon={<Lock className="h-3.5 w-3.5" />} />
                    <AppSelect
                      label={t('access.role')}
                      value={newRole}
                      onValueChange={(v) => {
                        if (v === 'member' || v === 'admin') setNewRole(v);
                      }}
                      options={[
                        { value: 'member', label: t('access.roleMember') },
                        { value: 'admin', label: t('access.roleAdmin') },
                      ]}
                    />
                    {createUserMut.isError && (
                      <div className="text-xs text-rose-600 dark:text-rose-400">{createUserMut.error.message}</div>
                    )}
                    <div className="flex justify-end gap-2 pt-1">
                      <Dialog.Close asChild>
                        <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                      </Dialog.Close>
                      <Button type="submit" variant="primary" disabled={createUserMut.isPending}>
                        {t('access.addUserBtn')}
                      </Button>
                    </div>
                  </form>
                </AccessModal>
              </Dialog.Root>
            </div>

            <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {users.map((u) => (
                <div key={u.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                  <div className="flex items-center gap-2.5">
                    <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>{u.username}</span>
                    <CopyButton value={u.username} />
                    {u.displayName && <span style={{ color: 'var(--text-muted)' }}>{u.displayName}</span>}
                    <span className="rounded border px-1.5 py-0.5 text-[10px]" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}>
                      {u.role}
                    </span>
                  </div>
                  <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    {formatDate(u.createdAt)}
                  </span>
                </div>
              ))}
            </div>
          </Tabs.Content>
        )}
      </Tabs.Root>

      <ConfirmDialog
        open={Boolean(pendingRevokeToken)}
        onOpenChange={(open) => {
          if (!open) setPendingRevokeToken(null);
        }}
        title={t('confirm.revokeTokenTitle')}
        description={t('confirm.revokeTokenDesc')}
        targetName={pendingRevokeToken?.name}
        confirmLabel={t('common.confirm')}
        loading={revokeMut.isPending}
        onConfirm={() => {
          if (pendingRevokeToken) revokeMut.mutate(pendingRevokeToken.id);
        }}
      />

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
    </div>
  );
}

function AccessTab({ value, children }: { value: string; children: React.ReactNode }) {
  return (
    <Tabs.Trigger
      value={value}
      className="cursor-pointer border-b-2 border-transparent px-3 py-2.5 text-xs font-medium text-[var(--text-muted)] transition-colors hover:text-[var(--text-primary)] data-[state=active]:border-[var(--accent)] data-[state=active]:text-[var(--text-primary)]"
    >
      {children}
    </Tabs.Trigger>
  );
}

function AccessModal({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <Dialog.Portal>
      <Dialog.Overlay className="fixed inset-0 z-40 bg-black/45" />
      <Dialog.Content className="lin-dialog fixed top-1/2 left-1/2 z-50 max-h-[88vh] w-full max-w-md -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-xl p-5">
        <div className="mb-4 flex items-center justify-between">
          <Dialog.Title className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
            {title}
          </Dialog.Title>
          <Dialog.Close className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]" style={{ color: 'var(--text-muted)' }}>
            <X className="h-4 w-4" />
          </Dialog.Close>
        </div>
        {children}
      </Dialog.Content>
    </Dialog.Portal>
  );
}
