import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Check, Copy, KeyRound, Trash2 } from 'lucide-react';
import { createMyToken, listMyTokens, listUsers, revokeToken } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { TextInput } from '../components/ui/Input';
import { NumberInput } from '../components/ui/NumberInput';
import { formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function AccessPage() {
  const { t } = useI18n();
  const qc = useQueryClient();
  const [tokenName, setTokenName] = useState('');
  const [expiresInDays, setExpiresInDays] = useState(90);
  const [newPlaintext, setNewPlaintext] = useState('');
  const [copied, setCopied] = useState(false);

  const tokensQuery = useQuery({
    queryKey: ['tokens'],
    queryFn: async () => unwrap(await listMyTokens()),
  });

  const usersQuery = useQuery({
    queryKey: ['users'],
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

  const handleCreate = (e: FormEvent) => {
    e.preventDefault();
    createTokMut.mutate();
  };

  return (
    <div className="space-y-8">
      <div>
        <h1 className="text-2xl font-bold tracking-tight" style={{ color: 'var(--text-primary)' }}>
          {t('access.title')}
        </h1>
        <p className="mt-1 text-sm" style={{ color: 'var(--text-muted)' }}>
          {t('access.subtitle')}
        </p>
      </div>

      <section className="arka-surface space-y-4 rounded-xl p-5">
        <h2 className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
          {t('access.createToken')}
        </h2>
        <form onSubmit={handleCreate} className="flex flex-wrap items-end gap-3">
          <TextInput
            value={tokenName}
            onChange={setTokenName}
            required
            placeholder={t('access.tokenPlaceholder')}
            leftIcon={<KeyRound className="h-3.5 w-3.5" />}
            className="min-w-60 flex-1 max-w-sm"
          />
          <NumberInput
            value={expiresInDays}
            onChange={setExpiresInDays}
            min={1}
            max={3650}
            step={30}
            unit="d"
            className="w-36"
          />
          <Button type="submit" variant="primary" disabled={createTokMut.isPending}>
            <KeyRound className="h-3.5 w-3.5" /> {t('access.generate')}
          </Button>
        </form>
        {newPlaintext && (
          <div className="flex items-center justify-between gap-3 rounded-xl border border-emerald-500/35 bg-emerald-500/12 p-3.5 text-xs text-emerald-700 dark:text-emerald-200">
            <div className="min-w-0">
              <div className="font-semibold">{t('access.copyNotice')}</div>
              <code className="mt-1 block break-all font-mono font-bold">{newPlaintext}</code>
            </div>
            <Button
              size="sm"
              variant="emerald"
              onClick={() => {
                void navigator.clipboard.writeText(newPlaintext);
                setCopied(true);
                setTimeout(() => setCopied(false), 1600);
              }}
            >
              {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
              {copied ? t('common.copied') : t('common.copy')}
            </Button>
          </div>
        )}
      </section>

      <section className="space-y-3">
        <h2 className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
          {t('access.myTokens')}
        </h2>
        <div className="arka-surface overflow-hidden rounded-xl">
          <table className="w-full text-left text-xs">
            <thead
              className="border-b uppercase"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-default)',
                color: 'var(--text-muted)',
              }}
            >
              <tr>
                <th className="px-4 py-3 font-semibold">Name</th>
                <th className="px-4 py-3 font-semibold">Prefix</th>
                <th className="px-4 py-3 font-semibold">Last Used</th>
                <th className="px-4 py-3 font-semibold">Status</th>
                <th className="px-4 py-3 text-right font-semibold">{t('common.delete')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
              {(tokensQuery.data?.items ?? []).map((tok) => (
                <tr key={tok.id} style={{ borderColor: 'var(--border-default)' }}>
                  <td className="px-4 py-3 font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {tok.name}
                  </td>
                  <td className="px-4 py-3 font-mono" style={{ color: 'var(--text-secondary)' }}>
                    arkat_{tok.tokenPrefix}...
                  </td>
                  <td className="px-4 py-3" style={{ color: 'var(--text-muted)' }}>
                    {formatDate(tok.lastUsedAt)}
                  </td>
                  <td className="px-4 py-3 font-semibold">
                    {tok.revokedAt ? (
                      <span className="text-rose-500">Revoked</span>
                    ) : (
                      <span className="text-emerald-600 dark:text-emerald-400">Active</span>
                    )}
                  </td>
                  <td className="px-4 py-3 text-right">
                    {!tok.revokedAt && (
                      <button
                        type="button"
                        onClick={() => revokeMut.mutate(tok.id)}
                        className="cursor-pointer rounded-lg p-1.5 hover:bg-rose-500/15 hover:text-rose-500"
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
        </div>
      </section>

      <section className="space-y-3">
        <h2 className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
          {t('access.users')}
        </h2>
        <div className="arka-surface overflow-hidden rounded-xl">
          <table className="w-full text-left text-xs">
            <thead
              className="border-b uppercase"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-default)',
                color: 'var(--text-muted)',
              }}
            >
              <tr>
                <th className="px-4 py-3 font-semibold">Username</th>
                <th className="px-4 py-3 font-semibold">Display Name</th>
                <th className="px-4 py-3 font-semibold">Role</th>
                <th className="px-4 py-3 font-semibold">Created</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
              {(usersQuery.data?.items ?? []).map((u) => (
                <tr key={u.id} style={{ borderColor: 'var(--border-default)' }}>
                  <td className="px-4 py-3 font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {u.username}
                  </td>
                  <td className="px-4 py-3" style={{ color: 'var(--text-secondary)' }}>
                    {u.displayName || '—'}
                  </td>
                  <td className="px-4 py-3">
                    <span className="rounded-full bg-blue-500/12 px-2 py-0.5 font-semibold uppercase text-blue-600 dark:text-blue-400">
                      {u.role}
                    </span>
                  </td>
                  <td className="px-4 py-3" style={{ color: 'var(--text-muted)' }}>
                    {formatDate(u.createdAt)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
