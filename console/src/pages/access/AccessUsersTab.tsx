import { useState, type FormEvent } from 'react';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Lock, Mail, Pencil, Plus, User as UserIcon } from 'lucide-react';
import { createUser, updateUser } from '../../client/sdk.gen';
import type { User, UserList } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { CopyButton } from '../../components/ui/CopyButton';
import { TextInput } from '../../components/ui/Input';
import { Modal } from '../../components/ui/Modal';
import { SectionToolbar } from '../../components/ui/SectionToolbar';
import { AppSelect } from '../../components/ui/Select';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { AppSwitch } from '../../components/ui/Switch';
import { TableSkeleton } from '../../components/ui/TableSkeleton';
import { useToast } from '../../components/ui/Toast';
import { formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import type { UseQueryResult } from '@tanstack/react-query';
import { UserRepositoryAccessDialog } from './UserRepositoryAccessDialog';

export function AccessUsersTab({ usersQuery, currentUserId }: { usersQuery: UseQueryResult<UserList>; currentUserId?: string }) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [inspected, inspect] = useState<User>();
  const [userDialogOpen, setUserDialogOpen] = useState(false);
  const [editingUser, setEditingUser] = useState<User | null>(null);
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

  const openEditUser = (u: User) => {
    setEditingUser(u);
    setEditDisplayName(u.displayName ?? '');
    setEditEmail(u.email ?? '');
    setEditRole(u.role);
    setEditDisabled(Boolean(u.disabled));
    setEditResetPassword('');
  };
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
  const [search, setSearch] = useState('');
  const query = search.trim().toLowerCase();
  const users = (usersQuery.data?.items ?? []).filter((user) =>
    [user.username, user.displayName, user.email].some((value) => value?.toLowerCase().includes(query)));

  return (
    <>
      <Tabs.Content value="users">
        <SectionToolbar
          filters={<TextInput value={search} onChange={setSearch} clearable className="max-w-sm"
            inputLabel={t('account.search')} placeholder={t('account.search')} />}
          actions={
            <Button size="sm" variant="primary" onClick={() => setUserDialogOpen(true)}>
              <Plus className="h-3.5 w-3.5" />
              {t('access.createUser')}
            </Button>
          }
        />

        <div className="overflow-x-auto">
          <table className="w-full text-left text-[13px] max-lg:block">
            <thead
              className="max-lg:sr-only border-b text-[11px] font-medium uppercase tracking-wider"
              style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
            >
              <tr>
                <th className="whitespace-nowrap px-6 py-2.5">{t('access.colUser')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('access.colEmail')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('access.colRole')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('access.colStatus')}</th>
                <th className="hidden whitespace-nowrap px-4 py-2.5 lg:table-cell">{t('access.colCreated')}</th>
                <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y max-lg:block" style={{ borderColor: 'var(--border-subtle)' }}>
              {usersQuery.isLoading ? (
                <TableSkeleton rows={4} columns={6} />
              ) : !users.length ? (
                <tr><td colSpan={6} className="p-6 text-center text-xs text-[var(--text-muted)]">{t('account.noUsers')}</td></tr>
              ) : (
                users.map((u) => (
                  <tr key={u.id} className="lin-row max-lg:flex max-lg:flex-wrap max-lg:items-center max-lg:gap-2 max-lg:px-4 max-lg:py-3 max-lg:[&>td]:p-0" style={{ borderColor: 'var(--border-subtle)' }}>
                    <td className="px-6 py-2.5 max-lg:w-full">
                      <div className="flex flex-wrap items-center gap-2 break-all">
                        <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                          {u.username}
                        </span>
                        <CopyButton value={u.username} />
                        {u.displayName && (
                          <span style={{ color: 'var(--text-muted)' }}>{u.displayName}</span>
                        )}
                      </div>
                    </td>
                    <td className="break-all px-4 py-2.5 max-lg:w-full max-lg:text-xs" style={{ color: 'var(--text-secondary)' }}>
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
                    <td className="tabular-nums hidden whitespace-nowrap px-4 py-2.5 lg:table-cell" style={{ color: 'var(--text-muted)' }}>
                      {formatDate(u.createdAt)}
                    </td>
                    <td className="whitespace-nowrap px-6 py-2.5 text-right max-lg:ml-auto">
                      <Button size="sm" variant="ghost" onClick={() => inspect(u)}>{t('explain.access')}</Button>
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

      {inspected && <UserRepositoryAccessDialog user={inspected} close={() => inspect(undefined)} />}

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
            disabled={editingUser?.id === currentUserId}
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
              disabled={editingUser?.id === currentUserId}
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
    </>
  );
}
