import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Check, Copy, KeyRound, Lock, Pencil, Shield, Trash2, User, UserPlus, Users, X } from 'lucide-react';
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
import { TextInput } from '../components/ui/Input';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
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
  const qc = useQueryClient();
  const isAdmin = principal?.role === 'admin';

  const [tokenName, setTokenName] = useState('');
  const [expiresInDays, setExpiresInDays] = useState(90);
  const [newPlaintext, setNewPlaintext] = useState('');
  const [copied, setCopied] = useState(false);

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
  const [createdUsername, setCreatedUsername] = useState('');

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
      unwrap(await createMyToken({ body: { name: tokenName, expiresInDays } })),
    onSuccess: (res) => {
      setTokenName('');
      setNewPlaintext(res.plaintext);
      void qc.invalidateQueries({ queryKey: ['tokens'] });
    },
  });

  const revokeMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await revokeToken({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['tokens'] }),
  });

  const resetTeamForm = () => {
    setEditingTeamId('');
    setTeamName('');
    setTeamDesc('');
    setTeamRole('member');
    setTeamExtGroups('');
  };

  const saveTeamMut = useMutation({
    mutationFn: async () => {
      const extGroups = parseCommaList(teamExtGroups);
      if (editingTeamId) {
        return unwrap(
          await updateTeam({
            path: { id: editingTeamId },
            body: {
              name: teamName.trim(),
              description: teamDesc.trim(),
              role: teamRole,
              externalGroups: extGroups,
            },
          }),
        );
      }
      return unwrap(
        await createTeam({
          body: {
            name: teamName.trim(),
            description: teamDesc.trim(),
            role: teamRole,
            externalGroups: extGroups,
          },
        }),
      );
    },
    onSuccess: (saved) => {
      resetTeamForm();
      void qc.invalidateQueries({ queryKey: ['teams'] });
      if (selectedTeamId === saved.id) {
        void qc.invalidateQueries({ queryKey: ['teams', saved.id] });
      }
    },
  });

  const deleteTeamMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteTeam({ path: { id } })),
    onSuccess: (_, id) => {
      if (selectedTeamId === id) setSelectedTeamId('');
      if (editingTeamId === id) resetTeamForm();
      void qc.invalidateQueries({ queryKey: ['teams'] });
    },
  });

  const addMemberMut = useMutation({
    mutationFn: async () =>
      unwrapVoid(
        await addTeamMember({ path: { id: selectedTeamId, userId: addMemberUserId } }),
      ),
    onSuccess: () => {
      setAddMemberUserId('');
      void qc.invalidateQueries({ queryKey: ['teams'] });
      void qc.invalidateQueries({ queryKey: ['teams', selectedTeamId] });
    },
  });

  const removeMemberMut = useMutation({
    mutationFn: async (userId: string) =>
      unwrapVoid(await removeTeamMember({ path: { id: selectedTeamId, userId } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['teams'] });
      void qc.invalidateQueries({ queryKey: ['teams', selectedTeamId] });
    },
  });

  const createUserMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createUser({
          body: {
            username: newUsername.trim(),
            displayName: newDisplayName.trim(),
            password: newPassword,
            role: newRole,
          },
        }),
      ),
    onSuccess: (user) => {
      setNewUsername('');
      setNewDisplayName('');
      setNewPassword('');
      setNewRole('member');
      setCreatedUsername(user.username);
      void qc.invalidateQueries({ queryKey: ['users'] });
    },
  });

  const handleCreate = (e: FormEvent) => {
    e.preventDefault();
    createTokMut.mutate();
  };

  const handleSaveTeam = (e: FormEvent) => {
    e.preventDefault();
    if (!teamName.trim()) return;
    saveTeamMut.mutate();
  };

  const handleEditTeam = (team: Team) => {
    setEditingTeamId(team.id);
    setTeamName(team.name);
    setTeamDesc(team.description);
    setTeamRole(team.role);
    setTeamExtGroups((team.externalGroups ?? []).join(', '));
  };

  const handleCreateUser = (e: FormEvent) => {
    e.preventDefault();
    setCreatedUsername('');
    createUserMut.mutate();
  };

  const memberIds = new Set((teamDetailQuery.data?.members ?? []).map((m) => m.userId));
  const availableUsers = (usersQuery.data?.items ?? []).filter((u) => !memberIds.has(u.id));
  const principalTeams = principal?.teams ?? [];

  return (
    <div>
      <div
        className="flex flex-wrap items-start justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('access.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('access.subtitle')}
          </p>
        </div>
        {principalTeams.length > 0 && (
          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            <span style={{ color: 'var(--text-muted)' }}>{t('access.myTeams')}:</span>
            {principalTeams.map((team) => (
              <span
                key={team}
                className="inline-flex items-center gap-1 rounded border px-2 py-0.5 font-mono text-[11px]"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-secondary)',
                }}
              >
                <Users className="h-2.5 w-2.5" style={{ color: 'var(--text-muted)' }} />
                {team}
              </span>
            ))}
          </div>
        )}
      </div>

      {/* Create token bar */}
      <div className="space-y-3 border-b px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
        <form onSubmit={handleCreate} className="flex flex-wrap items-center gap-2.5">
          <TextInput
            value={tokenName}
            onChange={setTokenName}
            required
            placeholder={t('access.tokenPlaceholder')}
            leftIcon={<KeyRound className="h-3.5 w-3.5" />}
            className="w-64"
          />
          <NumberInput
            value={expiresInDays}
            onChange={setExpiresInDays}
            min={1}
            max={3650}
            step={30}
            unit="d"
            className="w-32"
          />
          <Button type="submit" variant="primary" disabled={createTokMut.isPending}>
            {t('access.generate')}
          </Button>
        </form>

        {newPlaintext && (
          <div
            className="flex items-center justify-between gap-3 rounded-md border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--accent-soft)',
              borderColor: 'var(--accent)',
              color: 'var(--text-primary)',
            }}
          >
            <div className="min-w-0">
              <div className="font-medium">{t('access.copyNotice')}</div>
              <code className="mt-0.5 block break-all font-mono font-semibold">{newPlaintext}</code>
            </div>
            <Button
              size="sm"
              variant="secondary"
              onClick={() => {
                void navigator.clipboard.writeText(newPlaintext);
                setCopied(true);
                setTimeout(() => setCopied(false), 1500);
              }}
            >
              {copied ? <Check className="h-3 w-3 text-emerald-500" /> : <Copy className="h-3 w-3" />}
              {copied ? t('common.copied') : t('common.copy')}
            </Button>
          </div>
        )}
      </div>

      {/* Tokens table */}
      <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
        <div
          className="border-b px-6 py-2 text-xs font-medium"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {t('access.myTokens')}
        </div>
        <table className="w-full text-left text-xs">
          <thead
            className="border-b text-[11px] font-medium uppercase tracking-wider"
            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
          >
            <tr>
              <th className="px-6 py-2.5">Name</th>
              <th className="px-4 py-2.5">Prefix</th>
              <th className="px-4 py-2.5">Last Used</th>
              <th className="px-4 py-2.5">Status</th>
              <th className="px-6 py-2.5 text-right">{t('common.delete')}</th>
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(tokensQuery.data?.items ?? []).map((tok) => (
              <tr key={tok.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                <td className="px-6 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                  {tok.name}
                </td>
                <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-muted)' }}>
                  arkat_{tok.tokenPrefix}…
                </td>
                <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                  {formatDate(tok.lastUsedAt)}
                </td>
                <td className="px-4 py-2.5">
                  <span className="inline-flex items-center gap-1.5">
                    <span
                      className="h-1.5 w-1.5 rounded-full"
                      style={{ backgroundColor: tok.revokedAt ? '#ef4444' : '#10b981' }}
                    />
                    <span style={{ color: 'var(--text-secondary)' }}>
                      {tok.revokedAt ? 'Revoked' : 'Active'}
                    </span>
                  </span>
                </td>
                <td className="px-6 py-2.5 text-right">
                  {!tok.revokedAt && (
                    <button
                      type="button"
                      onClick={() => revokeMut.mutate(tok.id)}
                      className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                      style={{ color: 'var(--text-muted)' }}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>

      {/* Organization Teams & Role Inheritance (admin only) */}
      {isAdmin && (
        <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
          <div
            className="border-b px-6 py-2 text-xs font-medium"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            {t('access.teams')}
          </div>

          <form
            onSubmit={handleSaveTeam}
            className="space-y-3 border-b px-6 py-4"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <div className="flex items-center justify-between gap-2">
              <div>
                <div className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                  {editingTeamId ? t('access.editTeam') : t('access.createTeam')}
                </div>
                <p className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {t('access.teamsHint')}
                </p>
              </div>
              {editingTeamId && (
                <Button size="sm" variant="ghost" onClick={resetTeamForm}>
                  <X className="h-3 w-3" />
                  {t('common.cancel')}
                </Button>
              )}
            </div>

            <div className="grid grid-cols-1 items-end gap-2.5 md:grid-cols-12">
              <TextInput
                label={t('access.teamName')}
                value={teamName}
                onChange={setTeamName}
                required
                placeholder={t('access.teamNamePlaceholder')}
                leftIcon={<Users className="h-3.5 w-3.5" />}
                className="md:col-span-2"
              />
              <TextInput
                label={t('access.teamDesc')}
                value={teamDesc}
                onChange={setTeamDesc}
                placeholder={t('access.teamDescPlaceholder')}
                className="md:col-span-3"
              />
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
                className="md:col-span-2"
              />
              <TextInput
                label={t('access.teamExtGroups')}
                value={teamExtGroups}
                onChange={setTeamExtGroups}
                placeholder={t('access.teamExtGroupsPlaceholder')}
                className="md:col-span-3"
              />
              <div className="md:col-span-2">
                <Button
                  type="submit"
                  variant="primary"
                  disabled={saveTeamMut.isPending}
                  className="w-full"
                >
                  <Shield className="h-3.5 w-3.5" />
                  {saveTeamMut.isPending
                    ? t('common.saving')
                    : editingTeamId
                      ? t('access.teamSaveBtn')
                      : t('access.teamAddBtn')}
                </Button>
              </div>
            </div>

            {saveTeamMut.isError && (
              <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
                {saveTeamMut.error.message}
              </div>
            )}
          </form>

          <table className="w-full text-left text-xs">
            <thead
              className="border-b text-[11px] font-medium uppercase tracking-wider"
              style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
            >
              <tr>
                <th className="px-6 py-2.5">{t('access.teamColName')}</th>
                <th className="px-4 py-2.5">{t('access.teamColRole')}</th>
                <th className="px-4 py-2.5">{t('access.teamColExtGroups')}</th>
                <th className="px-4 py-2.5">{t('access.teamColMembers')}</th>
                <th className="px-6 py-2.5 text-right">{t('repos.colActions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {(teamsQuery.data?.items ?? []).length === 0 ? (
                <tr>
                  <td colSpan={5} className="px-6 py-6 text-center" style={{ color: 'var(--text-muted)' }}>
                    {t('access.teamEmpty')}
                  </td>
                </tr>
              ) : (
                (teamsQuery.data?.items ?? []).map((team) => {
                  const isSelected = selectedTeamId === team.id;
                  return (
                    <tr
                      key={team.id}
                      className="lin-row"
                      style={{
                        borderColor: 'var(--border-subtle)',
                        backgroundColor: isSelected ? 'var(--bg-subtle)' : undefined,
                      }}
                    >
                      <td className="px-6 py-2.5">
                        <div className="font-medium" style={{ color: 'var(--text-primary)' }}>
                          {team.name}
                        </div>
                        {team.description && (
                          <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {team.description}
                          </div>
                        )}
                      </td>
                      <td className="px-4 py-2.5">
                        <span className="inline-flex items-center gap-1.5 font-medium uppercase" style={{ color: 'var(--text-secondary)' }}>
                          <span
                            className="h-1.5 w-1.5 rounded-full"
                            style={{ backgroundColor: team.role === 'admin' ? '#8b5cf6' : '#10b981' }}
                          />
                          {team.role}
                        </span>
                      </td>
                      <td className="px-4 py-2.5">
                        {(team.externalGroups ?? []).length > 0 ? (
                          <div className="flex flex-wrap gap-1">
                            {(team.externalGroups ?? []).map((grp) => (
                              <code
                                key={grp}
                                className="rounded border px-1.5 py-0.5 font-mono text-[11px]"
                                style={{
                                  backgroundColor: 'var(--bg-subtle)',
                                  borderColor: 'var(--border-subtle)',
                                  color: 'var(--text-secondary)',
                                }}
                              >
                                {grp}
                              </code>
                            ))}
                          </div>
                        ) : (
                          <span style={{ color: 'var(--text-muted)' }}>—</span>
                        )}
                      </td>
                      <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-secondary)' }}>
                        {team.memberCount}
                      </td>
                      <td className="px-6 py-2.5 text-right">
                        <div className="inline-flex items-center gap-1.5">
                          <Button
                            size="sm"
                            variant={isSelected ? 'primary' : 'secondary'}
                            onClick={() => setSelectedTeamId(isSelected ? '' : team.id)}
                          >
                            <Users className="h-3 w-3" />
                            {t('access.teamMembers')}
                          </Button>
                          <button
                            type="button"
                            onClick={() => handleEditTeam(team)}
                            className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
                            style={{ color: 'var(--text-muted)' }}
                            title={t('access.editTeam')}
                          >
                            <Pencil className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            disabled={deleteTeamMut.isPending}
                            onClick={() => deleteTeamMut.mutate(team.id)}
                            className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500 disabled:opacity-45"
                            style={{ color: 'var(--text-muted)' }}
                            title={t('common.delete')}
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

          {selectedTeamId && teamDetailQuery.data && (
            <div
              className="border-t px-6 py-4 space-y-3"
              style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {t('access.teamMembersTitle', { team: teamDetailQuery.data.name })}
                </div>
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    if (!addMemberUserId) return;
                    addMemberMut.mutate();
                  }}
                  className="flex items-center gap-2"
                >
                  <AppSelect
                    value={addMemberUserId}
                    onValueChange={setAddMemberUserId}
                    placeholder={t('access.teamSelectUser')}
                    options={availableUsers.map((u) => ({
                      value: u.id,
                      label: u.username,
                      description: u.displayName || u.role,
                    }))}
                    className="w-56"
                  />
                  <Button
                    type="submit"
                    size="sm"
                    variant="primary"
                    disabled={!addMemberUserId || addMemberMut.isPending}
                  >
                    <UserPlus className="h-3 w-3" />
                    {t('access.teamAddMember')}
                  </Button>
                </form>
              </div>

              <div
                className="overflow-hidden rounded-md border"
                style={{ backgroundColor: 'var(--bg-app)', borderColor: 'var(--border-subtle)' }}
              >
                <table className="w-full text-left text-xs">
                  <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                    {(teamDetailQuery.data.members ?? []).length === 0 ? (
                      <tr>
                        <td className="px-4 py-4 text-center" style={{ color: 'var(--text-muted)' }}>
                          {t('access.teamNoMembers')}
                        </td>
                      </tr>
                    ) : (
                      (teamDetailQuery.data.members ?? []).map((m) => (
                        <tr key={m.userId} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                          <td className="px-4 py-2 font-medium" style={{ color: 'var(--text-primary)' }}>
                            {m.username}
                            {m.displayName && (
                              <span className="ml-2 font-normal" style={{ color: 'var(--text-muted)' }}>
                                {m.displayName}
                              </span>
                            )}
                          </td>
                          <td className="px-4 py-2 uppercase" style={{ color: 'var(--text-secondary)' }}>
                            {m.userRole}
                          </td>
                          <td className="px-4 py-2">
                            <span
                              className="inline-flex items-center rounded border px-1.5 py-0.5 text-[11px]"
                              style={{
                                backgroundColor: 'var(--bg-subtle)',
                                borderColor: 'var(--border-subtle)',
                                color: 'var(--text-secondary)',
                              }}
                            >
                              {m.source === 'ldap'
                                ? t('access.teamSourceLdap')
                                : m.source === 'oidc'
                                  ? t('access.teamSourceOidc')
                                  : t('access.teamSourceManual')}
                            </span>
                          </td>
                          <td className="tabular-nums px-4 py-2" style={{ color: 'var(--text-muted)' }}>
                            {formatDate(m.createdAt)}
                          </td>
                          <td className="px-4 py-2 text-right">
                            <button
                              type="button"
                              disabled={removeMemberMut.isPending}
                              onClick={() => removeMemberMut.mutate(m.userId)}
                              className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500 disabled:opacity-45"
                              style={{ color: 'var(--text-muted)' }}
                              title={t('common.delete')}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </td>
                        </tr>
                      ))
                    )}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </section>
      )}

      {/* Users management (admin only) */}
      {isAdmin && (
        <section>
          <div
            className="border-b px-6 py-2 text-xs font-medium"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            {t('access.users')}
          </div>

          <form
            onSubmit={handleCreateUser}
            className="space-y-3 border-b px-6 py-4"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <div className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
              {t('access.createUser')}
            </div>
            <div className="grid grid-cols-1 items-end gap-2.5 md:grid-cols-12">
              <TextInput
                label={t('access.username')}
                value={newUsername}
                onChange={setNewUsername}
                required
                placeholder={t('access.usernamePlaceholder')}
                leftIcon={<User className="h-3.5 w-3.5" />}
                className="md:col-span-3"
              />
              <TextInput
                label={t('access.displayName')}
                value={newDisplayName}
                onChange={setNewDisplayName}
                placeholder={t('access.displayNamePlaceholder')}
                className="md:col-span-3"
              />
              <TextInput
                label={t('access.password')}
                type="password"
                value={newPassword}
                onChange={setNewPassword}
                required
                placeholder={t('access.passwordPlaceholder')}
                leftIcon={<Lock className="h-3.5 w-3.5" />}
                className="md:col-span-2"
              />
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
                className="md:col-span-2"
              />
              <div className="md:col-span-2">
                <Button
                  type="submit"
                  variant="primary"
                  disabled={createUserMut.isPending}
                  className="w-full"
                >
                  <UserPlus className="h-3.5 w-3.5" />
                  {createUserMut.isPending ? t('common.creating') : t('access.addUserBtn')}
                </Button>
              </div>
            </div>

            {createUserMut.isError && (
              <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
                {createUserMut.error.message}
              </div>
            )}

            {createdUsername && (
              <div
                className="flex items-center gap-2 rounded-md border px-2.5 py-2 text-xs"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-primary)',
                }}
              >
                <Check className="h-3.5 w-3.5 text-emerald-500" />
                <span>{t('access.userCreated', { username: createdUsername })}</span>
              </div>
            )}
          </form>

          <table className="w-full text-left text-xs">
            <thead
              className="border-b text-[11px] font-medium uppercase tracking-wider"
              style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
            >
              <tr>
                <th className="px-6 py-2.5">{t('access.username')}</th>
                <th className="px-4 py-2.5">{t('access.displayName')}</th>
                <th className="px-4 py-2.5">{t('access.role')}</th>
                <th className="px-6 py-2.5">Created</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {(usersQuery.data?.items ?? []).map((u) => (
                <tr key={u.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                  <td className="px-6 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                    {u.username}
                  </td>
                  <td className="px-4 py-2.5" style={{ color: 'var(--text-secondary)' }}>
                    {u.displayName || '—'}
                  </td>
                  <td className="px-4 py-2.5 uppercase" style={{ color: 'var(--text-secondary)' }}>
                    {u.role}
                  </td>
                  <td className="tabular-nums px-6 py-2.5" style={{ color: 'var(--text-muted)' }}>
                    {formatDate(u.createdAt)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </section>
      )}
    </div>
  );
}
