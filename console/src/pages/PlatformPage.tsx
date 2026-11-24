import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { HardDrive, RotateCcw, ShieldCheck, Trash2, Webhook } from 'lucide-react';
import {
  createWebhook,
  deleteOidcProvider,
  deleteWebhook,
  listOidcProviders,
  listWebhookDeliveries,
  listWebhooks,
  replayWebhookDelivery,
  runBlobGc,
  upsertOidcProvider,
} from '../client/sdk.gen';
import { formatBytes, formatDate, unwrap, unwrapVoid } from '../lib/api';

export function PlatformPage() {
  const qc = useQueryClient();
  const [whName, setWhName] = useState('');
  const [whUrl, setWhUrl] = useState('');
  const [whSecret, setWhSecret] = useState('');
  const [selectedWhId, setSelectedWhId] = useState('');

  const [oidcName, setOidcName] = useState('');
  const [oidcIssuer, setOidcIssuer] = useState('');
  const [oidcClientId, setOidcClientId] = useState('');
  const [oidcRedirect, setOidcRedirect] = useState('http://localhost:8080/auth/oidc/callback');

  const webhooksQuery = useQuery({
    queryKey: ['webhooks'],
    queryFn: async () => unwrap(await listWebhooks()),
  });

  const deliveriesQuery = useQuery({
    queryKey: ['webhooks', selectedWhId, 'deliveries'],
    enabled: Boolean(selectedWhId),
    queryFn: async () => unwrap(await listWebhookDeliveries({ path: { id: selectedWhId } })),
  });

  const oidcQuery = useQuery({
    queryKey: ['oidc', 'providers'],
    queryFn: async () => unwrap(await listOidcProviders()),
  });

  const createWhMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createWebhook({
          body: { name: whName, url: whUrl, secret: whSecret, events: ['*'] },
        }),
      ),
    onSuccess: (wh) => {
      setWhName('');
      setWhUrl('');
      setWhSecret('');
      setSelectedWhId(wh.id);
      void qc.invalidateQueries({ queryKey: ['webhooks'] });
    },
  });

  const deleteWhMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteWebhook({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['webhooks'] }),
  });

  const replayMut = useMutation({
    mutationFn: async (id: string) => unwrap(await replayWebhookDelivery({ path: { id } })),
    onSuccess: () =>
      void qc.invalidateQueries({ queryKey: ['webhooks', selectedWhId, 'deliveries'] }),
  });

  const gcMut = useMutation({
    mutationFn: async (dryRun: boolean) =>
      unwrap(await runBlobGc({ body: { dryRun, limit: 500 } })),
  });

  const createOidcMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await upsertOidcProvider({
          body: {
            name: oidcName,
            issuerUrl: oidcIssuer,
            clientId: oidcClientId,
            redirectUrl: oidcRedirect,
            defaultRole: 'member',
          },
        }),
      ),
    onSuccess: () => {
      setOidcName('');
      setOidcIssuer('');
      setOidcClientId('');
      void qc.invalidateQueries({ queryKey: ['oidc', 'providers'] });
    },
  });

  const deleteOidcMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteOidcProvider({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['oidc', 'providers'] }),
  });

  const handleCreateWh = (e: FormEvent) => {
    e.preventDefault();
    createWhMut.mutate();
  };

  const handleCreateOidc = (e: FormEvent) => {
    e.preventDefault();
    createOidcMut.mutate();
  };

  return (
    <div className="space-y-8">
      <div>
        <h1 className="text-xl font-semibold tracking-tight text-zinc-100">
          Platform & Enterprise
        </h1>
        <p className="mt-1 text-sm text-zinc-400">
          EventBus webhooks, race-safe physical blob GC, and OpenID Connect identity providers.
        </p>
      </div>

      {/* Blob GC */}
      <section className="rounded-lg border border-zinc-800 bg-zinc-900/50 p-4 space-y-3">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 text-sm font-medium text-zinc-100">
            <HardDrive className="h-4 w-4 text-indigo-400" /> Storage Blob Garbage Collection
          </div>
          <div className="flex gap-2">
            <button
              type="button"
              disabled={gcMut.isPending}
              onClick={() => gcMut.mutate(true)}
              className="rounded-md border border-zinc-700 px-3 py-1.5 text-xs text-zinc-200 hover:bg-zinc-800"
            >
              Dry-Run Scan
            </button>
            <button
              type="button"
              disabled={gcMut.isPending}
              onClick={() => gcMut.mutate(false)}
              className="rounded-md bg-indigo-500 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-400"
            >
              Reclaim Orphan Blobs
            </button>
          </div>
        </div>
        {gcMut.data && (
          <div className="rounded-md border border-zinc-800 bg-zinc-950 p-3 text-xs text-zinc-300">
            {gcMut.data.dryRun ? 'Dry-run' : 'Completed'}: {gcMut.data.orphanedBlobs} orphaned blobs
            found, {gcMut.data.deletedBlobs} deleted ({formatBytes(gcMut.data.reclaimedBytes)}).
          </div>
        )}
      </section>

      {/* Webhooks */}
      <section className="space-y-3">
        <div className="flex items-center gap-2 text-sm font-medium text-zinc-100">
          <Webhook className="h-4 w-4 text-indigo-400" /> Event Webhooks (HMAC-SHA256)
        </div>
        <form
          onSubmit={handleCreateWh}
          className="grid grid-cols-1 gap-3 rounded-lg border border-zinc-800 bg-zinc-900/50 p-4 md:grid-cols-4"
        >
          <input
            value={whName}
            onChange={(e) => setWhName(e.target.value)}
            required
            placeholder="ci-notifier"
            className="rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
          />
          <input
            type="url"
            value={whUrl}
            onChange={(e) => setWhUrl(e.target.value)}
            required
            placeholder="https://hooks.internal/arka"
            className="rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
          />
          <input
            type="password"
            value={whSecret}
            onChange={(e) => setWhSecret(e.target.value)}
            placeholder="optional HMAC secret"
            className="rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
          />
          <button
            type="submit"
            className="rounded-md bg-indigo-500 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-400"
          >
            Add Webhook
          </button>
        </form>

        <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
          <table className="w-full text-left text-xs">
            <thead className="border-b border-zinc-800 bg-zinc-900/80 uppercase text-zinc-400">
              <tr>
                <th className="px-4 py-2.5">Name</th>
                <th className="px-4 py-2.5">Target URL</th>
                <th className="px-4 py-2.5">Events</th>
                <th className="px-4 py-2.5 text-right">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-800/70">
              {(webhooksQuery.data?.items ?? []).map((wh) => (
                <tr key={wh.id}>
                  <td className="px-4 py-2.5 font-medium text-zinc-200">{wh.name}</td>
                  <td className="px-4 py-2.5 font-mono text-zinc-400">{wh.url}</td>
                  <td className="px-4 py-2.5 font-mono text-indigo-300">
                    {(wh.events ?? []).join(', ')}
                  </td>
                  <td className="px-4 py-2.5 text-right space-x-2">
                    <button
                      type="button"
                      onClick={() => setSelectedWhId(wh.id)}
                      className="rounded bg-zinc-800 px-2 py-1 text-zinc-200 hover:bg-zinc-700"
                    >
                      Deliveries
                    </button>
                    <button
                      type="button"
                      onClick={() => deleteWhMut.mutate(wh.id)}
                      className="rounded p-1 text-zinc-500 hover:text-red-400"
                    >
                      <Trash2 className="inline h-3.5 w-3.5" />
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>

        {selectedWhId && (
          <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-zinc-800 bg-zinc-900/80 uppercase text-zinc-400">
                <tr>
                  <th className="px-4 py-2">Event</th>
                  <th className="px-4 py-2">Status</th>
                  <th className="px-4 py-2">Duration</th>
                  <th className="px-4 py-2">Time</th>
                  <th className="px-4 py-2 text-right">Replay</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-800/70">
                {(deliveriesQuery.data?.items ?? []).map((d) => (
                  <tr key={d.id}>
                    <td className="px-4 py-2 font-mono text-zinc-200">{d.eventAction}</td>
                    <td className="px-4 py-2">
                      <span className={d.success ? 'text-emerald-400' : 'text-red-400'}>
                        HTTP {d.statusCode}
                      </span>
                    </td>
                    <td className="px-4 py-2 text-zinc-400">{d.durationMs} ms</td>
                    <td className="px-4 py-2 text-zinc-500">{formatDate(d.createdAt)}</td>
                    <td className="px-4 py-2 text-right">
                      <button
                        type="button"
                        onClick={() => replayMut.mutate(d.id)}
                        className="inline-flex items-center gap-1 rounded border border-zinc-700 px-2 py-0.5 text-zinc-300 hover:bg-zinc-800"
                      >
                        <RotateCcw className="h-3 w-3" /> Replay
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* OIDC */}
      <section className="space-y-3">
        <div className="flex items-center gap-2 text-sm font-medium text-zinc-100">
          <ShieldCheck className="h-4 w-4 text-indigo-400" /> OIDC Identity Providers (PKCE S256)
        </div>
        <form
          onSubmit={handleCreateOidc}
          className="grid grid-cols-1 gap-3 rounded-lg border border-zinc-800 bg-zinc-900/50 p-4 md:grid-cols-5"
        >
          <input
            value={oidcName}
            onChange={(e) => setOidcName(e.target.value)}
            required
            placeholder="corp-sso"
            className="rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
          />
          <input
            type="url"
            value={oidcIssuer}
            onChange={(e) => setOidcIssuer(e.target.value)}
            required
            placeholder="https://idp.company.com"
            className="rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
          />
          <input
            value={oidcClientId}
            onChange={(e) => setOidcClientId(e.target.value)}
            required
            placeholder="arka-client-id"
            className="rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
          />
          <input
            type="url"
            value={oidcRedirect}
            onChange={(e) => setOidcRedirect(e.target.value)}
            required
            className="rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100"
          />
          <button
            type="submit"
            className="rounded-md bg-indigo-500 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-400"
          >
            Save Provider
          </button>
        </form>

        <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
          <table className="w-full text-left text-xs">
            <thead className="border-b border-zinc-800 bg-zinc-900/80 uppercase text-zinc-400">
              <tr>
                <th className="px-4 py-2.5">Name</th>
                <th className="px-4 py-2.5">Issuer</th>
                <th className="px-4 py-2.5">Client ID</th>
                <th className="px-4 py-2.5">Default Role</th>
                <th className="px-4 py-2.5 text-right">Delete</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-800/70">
              {(oidcQuery.data?.items ?? []).map((p) => (
                <tr key={p.id}>
                  <td className="px-4 py-2.5 font-medium text-zinc-200">{p.name}</td>
                  <td className="px-4 py-2.5 font-mono text-zinc-400">{p.issuerUrl}</td>
                  <td className="px-4 py-2.5 font-mono text-zinc-300">{p.clientId}</td>
                  <td className="px-4 py-2.5 uppercase text-indigo-300">{p.defaultRole}</td>
                  <td className="px-4 py-2.5 text-right">
                    <button
                      type="button"
                      onClick={() => deleteOidcMut.mutate(p.id)}
                      className="rounded p-1 text-zinc-500 hover:text-red-400"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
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
