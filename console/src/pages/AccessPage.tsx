import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Check, Copy, KeyRound, Lock, Trash2, User, UserPlus } from 'lucide-react';
import { createMyToken, createUser, listMyTokens, listUsers, revokeToken } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { TextInput } from '../components/ui/Input';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';

export function AccessPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const qc = useQueryClient();
  const isAdmin = principal?.role === 'admin';

  const [tokenName, setTokenName] = useState('');
  const [expiresInDays, setExpiresInDays] = useState(90);
  const [newPlaintext, setNewPlaintext] = useState('');
  const [copied, setCopied] = useState(false);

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

  const handleCreateUser = (e: FormEvent) => {
    e.preventDefault();
    setCreatedUsername('');
    createUserMut.mutate();
  };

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
