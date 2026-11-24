import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { KeyRound, Trash2 } from 'lucide-react';
import { createMyToken, listMyTokens, listUsers, revokeToken } from '../client/sdk.gen';
import { formatDate, unwrap, unwrapVoid } from '../lib/api';

export function AccessPage() {
  const qc = useQueryClient();
  const [tokenName, setTokenName] = useState('');
  const [newPlaintext, setNewPlaintext] = useState('');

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
      unwrap(await createMyToken({ body: { name: tokenName, expiresInDays: 90 } })),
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
        <h1 className="text-xl font-semibold tracking-tight text-zinc-100">Access & API Tokens</h1>
        <p className="mt-1 text-sm text-zinc-400">
          API tokens work seamlessly with Bearer auth, <code className="text-zinc-300">arkactl</code>,
          and Maven/curl Basic Auth passwords.
        </p>
      </div>

      <section className="space-y-4 rounded-lg border border-zinc-800 bg-zinc-900/50 p-4">
        <h2 className="text-sm font-medium text-zinc-200">Create API Token</h2>
        <form onSubmit={handleCreate} className="flex gap-3">
          <input
            value={tokenName}
            onChange={(e) => setTokenName(e.target.value)}
            required
            placeholder="ci-maven-deploy"
            className="max-w-xs flex-1 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100"
          />
          <button
            type="submit"
            disabled={createTokMut.isPending}
            className="inline-flex items-center gap-1.5 rounded-md bg-indigo-500 px-3.5 py-2 text-xs font-medium text-white hover:bg-indigo-400"
          >
            <KeyRound className="h-3.5 w-3.5" /> Generate Token
          </button>
        </form>
        {newPlaintext && (
          <div className="rounded-md border border-emerald-500/30 bg-emerald-500/10 p-3 text-xs text-emerald-200">
            <div className="font-medium">Copy your token now — it will not be shown again:</div>
            <code className="mt-1 block break-all font-mono text-emerald-100">{newPlaintext}</code>
          </div>
        )}
      </section>

      <section className="space-y-3">
        <h2 className="text-sm font-medium text-zinc-200">Your API Tokens</h2>
        <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
          <table className="w-full text-left text-xs">
            <thead className="border-b border-zinc-800 bg-zinc-900/80 uppercase text-zinc-400">
              <tr>
                <th className="px-4 py-2.5">Name</th>
                <th className="px-4 py-2.5">Prefix</th>
                <th className="px-4 py-2.5">Last Used</th>
                <th className="px-4 py-2.5">Status</th>
                <th className="px-4 py-2.5 text-right">Revoke</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-800/70">
              {(tokensQuery.data?.items ?? []).map((t) => (
                <tr key={t.id}>
                  <td className="px-4 py-2.5 font-medium text-zinc-200">{t.name}</td>
                  <td className="px-4 py-2.5 font-mono text-zinc-400">arkat_{t.tokenPrefix}...</td>
                  <td className="px-4 py-2.5 text-zinc-500">{formatDate(t.lastUsedAt)}</td>
                  <td className="px-4 py-2.5">
                    {t.revokedAt ? (
                      <span className="text-red-400">Revoked</span>
                    ) : (
                      <span className="text-emerald-400">Active</span>
                    )}
                  </td>
                  <td className="px-4 py-2.5 text-right">
                    {!t.revokedAt && (
                      <button
                        type="button"
                        onClick={() => revokeMut.mutate(t.id)}
                        className="rounded p-1 text-zinc-500 hover:text-red-400"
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
        <h2 className="text-sm font-medium text-zinc-200">Users</h2>
        <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
          <table className="w-full text-left text-xs">
            <thead className="border-b border-zinc-800 bg-zinc-900/80 uppercase text-zinc-400">
              <tr>
                <th className="px-4 py-2.5">Username</th>
                <th className="px-4 py-2.5">Display Name</th>
                <th className="px-4 py-2.5">Role</th>
                <th className="px-4 py-2.5">Created</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-800/70">
              {(usersQuery.data?.items ?? []).map((u) => (
                <tr key={u.id}>
                  <td className="px-4 py-2.5 font-medium text-zinc-200">{u.username}</td>
                  <td className="px-4 py-2.5 text-zinc-400">{u.displayName || '—'}</td>
                  <td className="px-4 py-2.5 uppercase text-indigo-300">{u.role}</td>
                  <td className="px-4 py-2.5 text-zinc-500">{formatDate(u.createdAt)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
