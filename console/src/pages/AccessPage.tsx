import { useState, type FormEvent } from 'react';
import { useSearchParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ChevronDown,
  ChevronRight,
  KeyRound,
  Lock,
  Mail,
  Pencil,
  Plus,
  Terminal,
  Trash2,
  User as UserIcon,
  UserPlus,
  Users,
  X,
} from 'lucide-react';
import {
  addTeamMember,
  changeMyPassword,
  createMyToken,
  createTeam,
  createUser,
  deleteTeam,
  getTeam,
  listContentSelectors,
  listLdapProviders,
  listMyTokens,
  listOidcProviders,
  listTeams,
  listUsers,
  removeTeamMember,
  revokeToken,
  updateTeam,
  updateUser,
} from '../client/sdk.gen';
import type { ApiToken, Team, User } from '../client/types.gen';
import { ContentSelectorsTab } from '../components/ContentSelectorsTab';
import { SsoLdapTab } from '../components/SsoLdapTab';
import { AppTabsList, AppTabTrigger } from '../components/ui/AppTabs';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { EmptyState } from '../components/ui/EmptyState';
import { TextInput } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { StatusBadge, type StatusTone } from '../components/ui/StatusBadge';
import { AppSwitch } from '../components/ui/Switch';
import { TableSkeleton } from '../components/ui/TableSkeleton';
import { useToast } from '../components/ui/Toast';
import { formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import {
  ALL_CAPABILITIES,
  canManageContentSelectors,
  isPlatformAdmin,
  type Capability,
} from '../lib/m2Payloads';

function parseCommaList(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

const EXPIRING_SOON_DAYS = 14;

export function AccessPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const toast = useToast();
  const qc = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();
  const isAdmin = isPlatformAdmin(principal);
  const canSelectors = canManageContentSelectors(principal);

  const rawTab = searchParams.get('tab') ?? 'tokens';
  const activeTab =
    rawTab === 'selectors' && canSelectors
      ? 'selectors'
      : rawTab === 'teams' && isAdmin
        ? 'teams'
        : rawTab === 'users' && isAdmin
          ? 'users'
          : (rawTab === 'sso' || rawTab === 'identity') && isAdmin
            ? 'sso'
            : 'tokens';

  const handleTabChange = (nextTab: string) => {
    const next = new URLSearchParams(searchParams);
    if (nextTab === 'tokens') next.delete('tab');
    else next.set('tab', nextTab);
    setSearchParams(next, { replace: true });
  };

  const [guideOpen, setGuideOpen] = useState(false);

  const [tokenDialogOpen, setTokenDialogOpen] = useState(false);
  const [teamDialogOpen, setTeamDialogOpen] = useState(false);
  const [userDialogOpen, setUserDialogOpen] = useState(false);
  const [passwordDialogOpen, setPasswordDialogOpen] = useState(false);
  const [editingUser, setEditingUser] = useState<User | null>(null);

  const [pendingRevokeToken, setPendingRevokeToken] = useState<{ id: string; name: string } | null>(null);
  const [pendingDeleteTeam, setPendingDeleteTeam] = useState<{ id: string; name: string } | null>(null);
  const [pendingRemoveMember, setPendingRemoveMember] = useState<{ userId: string; username: string } | null>(null);

  // Token form
  const [tokenName, setTokenName] = useState('');
  const [expiresInDays, setExpiresInDays] = useState(90);
  const [newPlaintext, setNewPlaintext] = useState('');

  // Change own password form
  const [currentPassword, setCurrentPassword] = useState('');
  const [nextPassword, setNextPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [passwordFormErr, setPasswordFormErr] = useState('');

  // Team form
  const [editingTeamId, setEditingTeamId] = useState('');
  const [teamName, setTeamName] = useState('');
  const [teamDesc, setTeamDesc] = useState('');
  const [teamRole, setTeamRole] = useState<'member' | 'admin'>('member');
  const [teamExtGroups, setTeamExtGroups] = useState('');
  const [teamCapabilities, setTeamCapabilities] = useState<Capability[]>([]);
  const [selectedTeamId, setSelectedTeamId] = useState('');
  const [addMemberUserId, setAddMemberUserId] = useState('');

  // Create user form
  const [newUsername, setNewUsername] = useState('');
  const [newDisplayName, setNewDisplayName] = useState('');
  const [newEmail, setNewEmail] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [newRole, setNewRole] = useState<'member' | 'admin'>('member');

  // Edit user form
  const [editDisplayName, setEditDisplayName] = useState('');
  const [editEmail, setEditEmail] = useState('');
  const [editRole, setEditRole] = useState<'member' | 'admin'>('member');
  const [editDisabled, setEditDisabled] = useState(false);
  const [editResetPassword, setEditResetPassword] = useState('');

  const tokensQuery = useQuery({
    queryKey: ['tokens'],
    queryFn: async () => unwrap(await listMyTokens()),
  });

  const selectorsCountQuery = useQuery({
    queryKey: ['security', 'content-selectors'],
    enabled: canSelectors,
    queryFn: async () => unwrap(await listContentSelectors()),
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

  const oidcCountQuery = useQuery({
    queryKey: ['oidc', 'providers'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listOidcProviders()),
  });

  const ldapCountQuery = useQuery({
    queryKey: ['ldap', 'providers'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listLdapProviders()),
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

  const changePwdMut = useMutation({
    mutationFn: async () =>
      unwrapVoid(
        await changeMyPassword({
          body: {
            currentPassword,
            newPassword: nextPassword,
          },
        }),
      ),
    onSuccess: () => {
      setCurrentPassword('');
      setNextPassword('');
      setConfirmPassword('');
      setPasswordFormErr('');
      setPasswordDialogOpen(false);
      toast.success(t('access.passwordChanged'));
    },
    onError: (err) => toast.apiError(err),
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

  const openEditUser = (u: User) => {
    setEditingUser(u);
    setEditDisplayName(u.displayName ?? '');
    setEditEmail(u.email ?? '');
    setEditRole(u.role);
    setEditDisabled(Boolean(u.disabled));
    setEditResetPassword('');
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

  const createUserMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createUser({
          body: {
            username: newUsername.trim(),
            displayName: newDisplayName.trim() || undefined,
            email: newEmail.trim() || undefined,
            password: newPassword,
            role: newRole,
          },
        }),
      ),
    onSuccess: () => {
      setNewUsername('');
      setNewDisplayName('');
      setNewEmail('');
      setNewPassword('');
      setNewRole('member');
      setUserDialogOpen(false);
      toast.success(t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['users'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const updateUserMut = useMutation({
    mutationFn: async () => {
      if (!editingUser) throw new Error('No user selected');
      return unwrap(
        await updateUser({
          path: { id: editingUser.id },
          body: {
            displayName: editDisplayName.trim(),
            email: editEmail.trim(),
            role: editRole,
            disabled: editDisabled,
            password: editResetPassword.trim() || undefined,
          },
        }),
      );
    },
    onSuccess: () => {
      setEditingUser(null);
      setEditResetPassword('');
      toast.success(t('toast.updated'));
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

  const getTokenStatus = (tok: ApiToken): { tone: StatusTone; label: string; isInactive: boolean } => {
    if (tok.revokedAt) {
      return { tone: 'neutral', label: t('access.tokenRevoked'), isInactive: true };
    }
    if (tok.expiresAt) {
      const expMs = new Date(tok.expiresAt).getTime();
      const now = Date.now();
      if (expMs <= now) {
        return { tone: 'danger', label: t('access.tokenExpired'), isInactive: true };
      }
      const daysLeft = Math.ceil((expMs - now) / (1000 * 60 * 60 * 24));
      if (daysLeft <= EXPIRING_SOON_DAYS) {
        return {
          tone: 'warning',
          label: t('access.tokenExpiringSoon', { days: daysLeft }),
          isInactive: false,
        };
      }
    }
    return { tone: 'success', label: t('access.tokenActive'), isInactive: false };
  };

  return (
    <div>
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1
            className="text-[19px] font-semibold tracking-[-0.02em]"
            style={{ color: 'var(--text-primary)' }}
          >
            {t('access.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('access.subtitle')}
          </p>
        </div>

        <Button
          size="sm"
          variant="secondary"
          onClick={() => {
            setPasswordFormErr('');
            setPasswordDialogOpen(true);
          }}
        >
          <Lock className="h-3.5 w-3.5" />
          {t('access.changePassword')}
        </Button>
      </div>

      <Tabs.Root value={activeTab} onValueChange={handleTabChange}>
        <AppTabsList>
          <AppTabTrigger value="tokens">
            {t('access.myTokens')} ({tokens.length})
          </AppTabTrigger>
          {canSelectors && (
            <AppTabTrigger value="selectors">
              {t('access.tabSelectors')} ({selectorsCountQuery.data?.items?.length ?? 0})
            </AppTabTrigger>
          )}
          {isAdmin && (
            <AppTabTrigger value="teams">
              {t('access.tabTeams')} ({teams.length})
            </AppTabTrigger>
          )}
          {isAdmin && (
            <AppTabTrigger value="users">
              {t('access.users')} ({users.length})
            </AppTabTrigger>
          )}
          {isAdmin && (
            <AppTabTrigger value="sso">
              {t('access.tabSso')} ({(oidcCountQuery.data?.items?.length ?? 0) + (ldapCountQuery.data?.items?.length ?? 0)})
            </AppTabTrigger>
          )}
        </AppTabsList>

        {/* Tab 1: API Tokens */}
        <Tabs.Content value="tokens">
          <div className="max-w-5xl space-y-5 px-6 py-5">
            <div
              className="overflow-hidden rounded-lg border"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
            >
              <div
                className="flex items-center justify-between border-b px-5 py-2.5"
                style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
              >
                <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                  <KeyRound className="h-3.5 w-3.5" />
                  {t('access.myTokens')} ({tokens.length})
                </span>
                <Button size="sm" variant="primary" onClick={() => setTokenDialogOpen(true)}>
                  <Plus className="h-3.5 w-3.5" />
                  {t('access.createToken')}
                </Button>
              </div>

              {newPlaintext && (
                <div
                  className="flex flex-wrap items-center justify-between gap-2 border-b px-5 py-3 text-xs"
                  style={{ backgroundColor: 'var(--accent-soft)', borderColor: 'var(--border-subtle)' }}
                >
                  <div className="min-w-0 space-y-0.5">
                    <div className="font-medium" style={{ color: 'var(--text-primary)' }}>
                      {t('access.copyNotice')}
                    </div>
                    <div className="break-all font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>
                      {newPlaintext}
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <CopyButton value={newPlaintext} label={t('common.copy')} />
                    <button
                      type="button"
                      onClick={() => setNewPlaintext('')}
                      aria-label={t('common.close')}
                      title={t('common.close')}
                      className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
                    >
                      <X className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              )}

              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead
                    className="border-b text-[11px] font-medium uppercase tracking-wider"
                    style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
                  >
                    <tr>
                      <th className="whitespace-nowrap px-5 py-2.5">{t('access.tokenColName')}</th>
                      <th className="whitespace-nowrap px-4 py-2.5">{t('access.tokenColStatus')}</th>
                      <th className="whitespace-nowrap px-4 py-2.5">{t('access.tokenColExpires')}</th>
                      <th className="hidden whitespace-nowrap px-4 py-2.5 md:table-cell">{t('access.tokenColLastUsed')}</th>
                      <th className="hidden whitespace-nowrap px-4 py-2.5 lg:table-cell">{t('access.colCreated')}</th>
                      <th className="whitespace-nowrap px-5 py-2.5 text-right">{t('repos.colActions')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                    {tokensQuery.isLoading ? (
                      <TableSkeleton rows={4} columns={6} />
                    ) : tokens.length === 0 ? (
                      <tr>
                        <td colSpan={6}>
                          <EmptyState
                            icon={<KeyRound className="h-4 w-4" />}
                            title={t('access.tokenEmpty')}
                            description={t('access.tokenEmptyDesc')}
                            action={
                              <Button size="sm" variant="primary" onClick={() => setTokenDialogOpen(true)}>
                                <Plus className="h-3.5 w-3.5" />
                                {t('access.createToken')}
                              </Button>
                            }
                          />
                        </td>
                      </tr>
                    ) : (
                      tokens.map((tok) => {
                        const status = getTokenStatus(tok);
                        return (
                          <tr key={tok.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                            <td className="px-5 py-2.5">
                              <div className="flex flex-wrap items-center gap-2">
                                <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                                  {tok.name}
                                </span>
                                <span
                                  className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[11px]"
                                  style={{
                                    borderColor: 'var(--border-subtle)',
                                    backgroundColor: 'var(--bg-subtle)',
                                    color: 'var(--text-muted)',
                                  }}
                                >
                                  {tok.tokenPrefix}…
                                  <CopyButton value={tok.tokenPrefix} />
                                </span>
                              </div>
                            </td>
                            <td className="whitespace-nowrap px-4 py-2.5">
                              <StatusBadge tone={status.tone}>{status.label}</StatusBadge>
                            </td>
                            <td className="tabular-nums whitespace-nowrap px-4 py-2.5" style={{ color: 'var(--text-secondary)' }}>
                              {tok.expiresAt ? formatDate(tok.expiresAt) : t('access.tokenNeverExpires')}
                            </td>
                            <td className="tabular-nums hidden whitespace-nowrap px-4 py-2.5 md:table-cell" style={{ color: 'var(--text-muted)' }}>
                              {tok.lastUsedAt ? formatDate(tok.lastUsedAt) : t('access.tokenNeverUsed')}
                            </td>
                            <td className="tabular-nums hidden whitespace-nowrap px-4 py-2.5 lg:table-cell" style={{ color: 'var(--text-muted)' }}>
                              {formatDate(tok.createdAt)}
                            </td>
                            <td className="whitespace-nowrap px-5 py-2.5 text-right">
                              <button
                                type="button"
                                disabled={Boolean(tok.revokedAt)}
                                onClick={() => setPendingRevokeToken({ id: tok.id, name: tok.name })}
                                className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)] disabled:cursor-not-allowed disabled:opacity-35"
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
            </div>

            {/* Collapsible CLI / Package Manager Token Quick Reference */}
            <TokenUsageQuickRef
              open={guideOpen}
              onToggle={() => setGuideOpen((v) => !v)}
              username={principal?.username ?? '<USERNAME>'}
              tokenPlaceholder={newPlaintext || '<TOKEN>'}
            />
          </div>
        </Tabs.Content>

        {/* Tab: Content Selectors */}
        {canSelectors && (
          <Tabs.Content value="selectors">
            <ContentSelectorsTab />
          </Tabs.Content>
        )}

        {/* Tab 2: Teams */}
        {isAdmin && (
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
        )}

        {/* Tab 3: Platform Users */}
        {isAdmin && (
          <Tabs.Content value="users">
            <div
              className="flex items-center justify-between border-b px-6 py-2.5"
              style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
            >
              <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                <UserIcon className="h-3.5 w-3.5" />
                {t('access.users')} ({users.length})
              </span>
              <Button size="sm" variant="primary" onClick={() => setUserDialogOpen(true)}>
                <Plus className="h-3.5 w-3.5" />
                {t('access.createUser')}
              </Button>
            </div>

            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead
                  className="border-b text-[11px] font-medium uppercase tracking-wider"
                  style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
                >
                  <tr>
                    <th className="whitespace-nowrap px-6 py-2.5">{t('access.colUser')}</th>
                    <th className="whitespace-nowrap px-4 py-2.5">{t('access.colEmail')}</th>
                    <th className="whitespace-nowrap px-4 py-2.5">{t('access.colRole')}</th>
                    <th className="whitespace-nowrap px-4 py-2.5">{t('access.colStatus')}</th>
                    <th className="hidden whitespace-nowrap px-4 py-2.5 md:table-cell">{t('access.colCreated')}</th>
                    <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
                  </tr>
                </thead>
                <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                  {usersQuery.isLoading ? (
                    <TableSkeleton rows={4} columns={6} />
                  ) : (
                    users.map((u) => (
                      <tr key={u.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                        <td className="px-6 py-2.5">
                          <div className="flex items-center gap-2">
                            <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                              {u.username}
                            </span>
                            <CopyButton value={u.username} />
                            {u.displayName && (
                              <span style={{ color: 'var(--text-muted)' }}>{u.displayName}</span>
                            )}
                          </div>
                        </td>
                        <td className="whitespace-nowrap px-4 py-2.5" style={{ color: 'var(--text-secondary)' }}>
                          {u.email || '—'}
                        </td>
                        <td className="whitespace-nowrap px-4 py-2.5">
                          <StatusBadge tone={u.role === 'admin' ? 'info' : 'neutral'} dot={false}>
                            {u.role === 'admin' ? t('access.roleAdmin') : t('access.roleMember')}
                          </StatusBadge>
                        </td>
                        <td className="whitespace-nowrap px-4 py-2.5">
                          <StatusBadge tone={u.disabled ? 'danger' : 'success'}>
                            {u.disabled ? t('access.userStatusDisabled') : t('access.userStatusActive')}
                          </StatusBadge>
                        </td>
                        <td className="tabular-nums hidden whitespace-nowrap px-4 py-2.5 md:table-cell" style={{ color: 'var(--text-muted)' }}>
                          {formatDate(u.createdAt)}
                        </td>
                        <td className="whitespace-nowrap px-6 py-2.5 text-right">
                          <Button
                            size="sm"
                            variant="secondary"
                            onClick={() => openEditUser(u)}
                            aria-label={t('access.editUser')}
                            title={t('access.editUser')}
                          >
                            <Pencil className="h-3 w-3" />
                            <span className="hidden sm:inline">{t('access.editUser')}</span>
                          </Button>
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </Tabs.Content>
        )}

        {/* Tab 4: SSO & LDAP (Admin-only) */}
        {isAdmin && (
          <Tabs.Content value="sso">
            <SsoLdapTab />
          </Tabs.Content>
        )}
      </Tabs.Root>

      {/* Create Token Modal */}
      <Modal open={tokenDialogOpen} onOpenChange={setTokenDialogOpen} title={t('access.createToken')} size="sm">
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            if (!tokenName.trim()) return;
            createTokMut.mutate();
          }}
          className="space-y-3.5"
        >
          <TextInput
            label={t('access.tokenName')}
            value={tokenName}
            onChange={setTokenName}
            required
            placeholder={t('access.tokenPlaceholder')}
          />
          <NumberInput
            label={t('access.tokenExpiresDays')}
            value={expiresInDays}
            onChange={setExpiresInDays}
            min={1}
            max={365}
            unit="d"
          />
          {createTokMut.isError && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {createTokMut.error.message}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setTokenDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={createTokMut.isPending}>
              {t('access.generate')}
            </Button>
          </div>
        </form>
      </Modal>

      {/* Change Own Password Modal */}
      <Modal
        open={passwordDialogOpen}
        onOpenChange={(open) => {
          setPasswordDialogOpen(open);
          if (!open) {
            setCurrentPassword('');
            setNextPassword('');
            setConfirmPassword('');
            setPasswordFormErr('');
          }
        }}
        title={t('access.changePassword')}
        size="sm"
      >
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            if (nextPassword !== confirmPassword) {
              setPasswordFormErr(t('access.passwordMismatch'));
              return;
            }
            setPasswordFormErr('');
            changePwdMut.mutate();
          }}
          className="space-y-3.5"
        >
          <TextInput
            label={t('access.currentPassword')}
            type="password"
            value={currentPassword}
            onChange={setCurrentPassword}
            required
            leftIcon={<Lock className="h-3.5 w-3.5" />}
          />
          <TextInput
            label={t('access.newPassword')}
            type="password"
            value={nextPassword}
            onChange={setNextPassword}
            required
            leftIcon={<Lock className="h-3.5 w-3.5" />}
          />
          <TextInput
            label={t('access.confirmPassword')}
            type="password"
            value={confirmPassword}
            onChange={setConfirmPassword}
            required
            leftIcon={<Lock className="h-3.5 w-3.5" />}
          />
          {(passwordFormErr || changePwdMut.isError) && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {passwordFormErr || changePwdMut.error?.message}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setPasswordDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={changePwdMut.isPending}>
              {changePwdMut.isPending ? t('common.saving') : t('common.save')}
            </Button>
          </div>
        </form>
      </Modal>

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

      {/* Create User Modal */}
      <Modal open={userDialogOpen} onOpenChange={setUserDialogOpen} title={t('access.createUser')} size="md">
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            createUserMut.mutate();
          }}
          className="space-y-3.5"
        >
          <TextInput label={t('access.username')} value={newUsername} onChange={setNewUsername} required placeholder={t('access.usernamePlaceholder')} leftIcon={<UserIcon className="h-3.5 w-3.5" />} />
          <TextInput label={t('access.displayName')} value={newDisplayName} onChange={setNewDisplayName} placeholder={t('access.displayNamePlaceholder')} />
          <TextInput label={t('access.email')} type="email" value={newEmail} onChange={setNewEmail} placeholder={t('access.emailPlaceholder')} leftIcon={<Mail className="h-3.5 w-3.5" />} />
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
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {createUserMut.error.message}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setUserDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={createUserMut.isPending}>
              {t('access.addUserBtn')}
            </Button>
          </div>
        </form>
      </Modal>

      {/* Edit User Modal */}
      <Modal
        open={Boolean(editingUser)}
        onOpenChange={(open) => {
          if (!open) setEditingUser(null);
        }}
        title={editingUser ? `${t('access.editUser')} · ${editingUser.username}` : t('access.editUser')}
        size="md"
      >
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            updateUserMut.mutate();
          }}
          className="space-y-3.5"
        >
          <TextInput
            label={t('access.displayName')}
            value={editDisplayName}
            onChange={setEditDisplayName}
            placeholder={t('access.displayNamePlaceholder')}
          />
          <TextInput
            label={t('access.email')}
            type="email"
            value={editEmail}
            onChange={setEditEmail}
            placeholder={t('access.emailPlaceholder')}
            leftIcon={<Mail className="h-3.5 w-3.5" />}
          />
          <AppSelect
            label={t('access.role')}
            value={editRole}
            disabled={editingUser?.id === principal?.userId}
            onValueChange={(v) => {
              if (v === 'member' || v === 'admin') setEditRole(v);
            }}
            options={[
              { value: 'member', label: t('access.roleMember') },
              { value: 'admin', label: t('access.roleAdmin') },
            ]}
          />
          <TextInput
            label={t('access.resetPassword')}
            type="password"
            value={editResetPassword}
            onChange={setEditResetPassword}
            placeholder={t('access.passwordPlaceholder')}
            leftIcon={<Lock className="h-3.5 w-3.5" />}
          />
          <div className="border-t pt-3" style={{ borderColor: 'var(--border-subtle)' }}>
            <AppSwitch
              checked={editDisabled}
              disabled={editingUser?.id === principal?.userId}
              onCheckedChange={setEditDisabled}
              label={t('access.userDisableSwitch')}
              description={t('access.userDisableHint')}
            />
          </div>
          {updateUserMut.isError && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {updateUserMut.error.message}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setEditingUser(null)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={updateUserMut.isPending}>
              {updateUserMut.isPending ? t('common.saving') : t('common.save')}
            </Button>
          </div>
        </form>
      </Modal>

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

function TokenUsageQuickRef({
  open,
  onToggle,
  username,
  tokenPlaceholder,
}: {
  open: boolean;
  onToggle: () => void;
  username: string;
  tokenPlaceholder: string;
}) {
  const { t } = useI18n();
  const origin = window.location.origin;
  const hostPath = origin.replace(/^https?:\/\//, '');

  const snippets = [
    {
      title: t('access.tokenGuideCli'),
      code: `arkactl --server ${origin} --token "${tokenPlaceholder}" repos list`,
    },
    {
      title: t('access.tokenGuideBearer'),
      code: `curl -H "Authorization: Bearer ${tokenPlaceholder}" ${origin}/api/v1/repositories`,
    },
    {
      title: t('access.tokenGuideMaven'),
      code: `<server>\n  <id>arka</id>\n  <username>${username}</username>\n  <password>${tokenPlaceholder}</password>\n</server>`,
    },
    {
      title: t('access.tokenGuideNpm'),
      code: `//${hostPath}/repository/npm-hosted/:_authToken=${tokenPlaceholder}`,
    },
  ];

  return (
    <section
      className="overflow-hidden rounded-lg border"
      style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
    >
      <button
        type="button"
        onClick={onToggle}
        className="flex w-full cursor-pointer items-center justify-between gap-2 px-5 py-3 text-left transition-colors hover:bg-[var(--bg-hover)]"
        style={{ backgroundColor: 'var(--bg-subtle)' }}
      >
        <div className="flex items-center gap-2">
          <Terminal className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
          <span className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
            {t('access.tokenGuideTitle')}
          </span>
          <span className="hidden text-[11px] sm:inline" style={{ color: 'var(--text-muted)' }}>
            · {t('access.tokenGuideHint')}
          </span>
        </div>
        {open ? (
          <ChevronDown className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
        ) : (
          <ChevronRight className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
        )}
      </button>

      {open && (
        <div
          className="grid grid-cols-1 gap-3 border-t p-5 md:grid-cols-2"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          {snippets.map((item) => (
            <div
              key={item.title}
              className="rounded-md border p-3"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
            >
              <div className="mb-1.5 flex items-center justify-between gap-2">
                <span className="text-[11px] font-medium" style={{ color: 'var(--text-secondary)' }}>
                  {item.title}
                </span>
                <CopyButton value={item.code} label={t('common.copy')} />
              </div>
              <pre
                className="overflow-x-auto rounded border px-2.5 py-2 font-mono text-[11px] leading-relaxed"
                style={{
                  backgroundColor: 'var(--bg-code)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-code)',
                }}
              >
                {item.code}
              </pre>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
