import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Globe, HardDrive, Key, RotateCcw, ShieldCheck, Trash2, Webhook } from 'lucide-react';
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
import { Button } from '../components/ui/Button';
import { TextInput } from '../components/ui/Input';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { formatBytes, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function PlatformPage() {
  const { t } = useI18n();
  const qc = useQueryClient();

  const [gcLimit, setGcLimit] = useState(500);

  const [whName, setWhName] = useState('');
  const [whUrl, setWhUrl] = useState('');
  const [whSecret, setWhSecret] = useState('');
  const [selectedWhId, setSelectedWhId] = useState('');

  const [oidcName, setOidcName] = useState('');
  const [oidcIssuer, setOidcIssuer] = useState('');
  const [oidcClientId, setOidcClientId] = useState('');
  const [oidcRedirect, setOidcRedirect] = useState('http://localhost:8080/auth/oidc/callback');
  const [oidcDefaultRole, setOidcDefaultRole] = useState<'member' | 'admin'>('member');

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
      unwrap(await runBlobGc({ body: { dryRun, limit: gcLimit } })),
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
            defaultRole: oidcDefaultRole,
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
        <h1 className="text-2xl font-bold tracking-tight" style={{ color: 'var(--text-primary)' }}>
          {t('platform.title')}
        </h1>
        <p className="mt-1 text-sm" style={{ color: 'var(--text-muted)' }}>
          {t('platform.subtitle')}
        </p>
      </div>

      {/* Blob GC */}
      <section className="arka-surface space-y-4 rounded-xl p-5">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="flex items-start gap-3">
            <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-amber-500/15 text-amber-600 dark:text-amber-400">
              <HardDrive className="h-4.5 w-4.5" />
            </span>
            <div>
              <div className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                {t('platform.gcTitle')}
              </div>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('platform.gcHint')}
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-end gap-2.5">
            <NumberInput
              value={gcLimit}
              onChange={setGcLimit}
              min={10}
              max={5000}
              step={50}
              unit="blobs"
              className="w-40"
            />
            <Button variant="secondary" disabled={gcMut.isPending} onClick={() => gcMut.mutate(true)}>
              {t('platform.gcDryRun')}
            </Button>
            <Button variant="primary" disabled={gcMut.isPending} onClick={() => gcMut.mutate(false)}>
              {t('platform.gcRun')}
            </Button>
          </div>
        </div>
        {gcMut.data && (
          <div
            className="rounded-lg border p-3 text-xs"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-default)',
              color: 'var(--text-primary)',
            }}
          >
            {gcMut.data.dryRun ? 'Dry-Run' : 'Completed'}: <b>{gcMut.data.orphanedBlobs}</b>{' '}
            orphaned blobs found, <b>{gcMut.data.deletedBlobs}</b> deleted (
            {formatBytes(gcMut.data.reclaimedBytes)}).
          </div>
        )}
      </section>

      {/* Webhooks */}
      <section className="space-y-3">
        <div className="flex items-center gap-2 text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
          <Webhook className="h-4 w-4 text-violet-500" /> {t('platform.whTitle')}
        </div>
        <form
          onSubmit={handleCreateWh}
          className="arka-surface grid grid-cols-1 gap-3 rounded-xl p-4 md:grid-cols-12"
        >
          <TextInput
            value={whName}
            onChange={setWhName}
            required
            placeholder="ci-notifier"
            className="md:col-span-3"
          />
          <TextInput
            type="url"
            value={whUrl}
            onChange={setWhUrl}
            required
            placeholder="https://hooks.internal/arka"
            leftIcon={<Globe className="h-3.5 w-3.5" />}
            className="md:col-span-4"
          />
          <TextInput
            type="password"
            value={whSecret}
            onChange={setWhSecret}
            placeholder="HMAC secret"
            leftIcon={<Key className="h-3.5 w-3.5" />}
            className="md:col-span-3"
          />
          <div className="md:col-span-2">
            <Button type="submit" variant="primary" className="w-full">
              {t('platform.whAdd')}
            </Button>
          </div>
        </form>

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
                <th className="px-4 py-3 font-semibold">Target URL</th>
                <th className="px-4 py-3 font-semibold">Events</th>
                <th className="px-4 py-3 text-right font-semibold">{t('repos.colActions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
              {(webhooksQuery.data?.items ?? []).map((wh) => (
                <tr key={wh.id} style={{ borderColor: 'var(--border-default)' }}>
                  <td className="px-4 py-3 font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {wh.name}
                  </td>
                  <td className="px-4 py-3 font-mono" style={{ color: 'var(--text-secondary)' }}>
                    {wh.url}
                  </td>
                  <td className="px-4 py-3 font-mono text-violet-600 dark:text-violet-400">
                    {(wh.events ?? []).join(', ')}
                  </td>
                  <td className="px-4 py-3 text-right space-x-1.5">
                    <Button size="sm" variant="secondary" onClick={() => setSelectedWhId(wh.id)}>
                      {t('platform.whDeliveries')}
                    </Button>
                    <button
                      type="button"
                      onClick={() => deleteWhMut.mutate(wh.id)}
                      className="cursor-pointer rounded-lg p-1.5 hover:bg-rose-500/15 hover:text-rose-500"
                      style={{ color: 'var(--text-muted)' }}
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
                  <th className="px-4 py-2.5">Event</th>
                  <th className="px-4 py-2.5">Status</th>
                  <th className="px-4 py-2.5">Duration</th>
                  <th className="px-4 py-2.5">Time</th>
                  <th className="px-4 py-2.5 text-right">{t('platform.whReplay')}</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
                {(deliveriesQuery.data?.items ?? []).map((d) => (
                  <tr key={d.id} style={{ borderColor: 'var(--border-default)' }}>
                    <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-primary)' }}>
                      {d.eventAction}
                    </td>
                    <td className="px-4 py-2.5 font-semibold">
                      <span className={d.success ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-500'}>
                        HTTP {d.statusCode}
                      </span>
                    </td>
                    <td className="px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                      {d.durationMs} ms
                    </td>
                    <td className="px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                      {formatDate(d.createdAt)}
                    </td>
                    <td className="px-4 py-2.5 text-right">
                      <Button size="sm" variant="secondary" onClick={() => replayMut.mutate(d.id)}>
                        <RotateCcw className="h-3 w-3" /> {t('platform.whReplay')}
                      </Button>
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
        <div className="flex items-center gap-2 text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
          <ShieldCheck className="h-4 w-4 text-emerald-500" /> {t('platform.oidcTitle')}
        </div>
        <form
          onSubmit={handleCreateOidc}
          className="arka-surface grid grid-cols-1 gap-3 rounded-xl p-4 md:grid-cols-12"
        >
          <TextInput
            value={oidcName}
            onChange={setOidcName}
            required
            placeholder="corp-sso"
            className="md:col-span-2"
          />
          <TextInput
            type="url"
            value={oidcIssuer}
            onChange={setOidcIssuer}
            required
            placeholder="https://idp.company.com"
            className="md:col-span-3"
          />
          <TextInput
            value={oidcClientId}
            onChange={setOidcClientId}
            required
            placeholder="arka-client-id"
            className="md:col-span-2"
          />
          <TextInput
            type="url"
            value={oidcRedirect}
            onChange={setOidcRedirect}
            required
            className="md:col-span-2"
          />
          <AppSelect
            value={oidcDefaultRole}
            onValueChange={(v) => {
              if (v === 'member' || v === 'admin') setOidcDefaultRole(v);
            }}
            options={[
              { value: 'member', label: 'Member' },
              { value: 'admin', label: 'Admin' },
            ]}
            className="md:col-span-1"
          />
          <div className="md:col-span-2">
            <Button type="submit" variant="primary" className="w-full">
              {t('platform.oidcSave')}
            </Button>
          </div>
        </form>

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
                <th className="px-4 py-3 font-semibold">Issuer</th>
                <th className="px-4 py-3 font-semibold">Client ID</th>
                <th className="px-4 py-3 font-semibold">Default Role</th>
                <th className="px-4 py-3 text-right font-semibold">{t('common.delete')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
              {(oidcQuery.data?.items ?? []).map((p) => (
                <tr key={p.id} style={{ borderColor: 'var(--border-default)' }}>
                  <td className="px-4 py-3 font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {p.name}
                  </td>
                  <td className="px-4 py-3 font-mono" style={{ color: 'var(--text-secondary)' }}>
                    {p.issuerUrl}
                  </td>
                  <td className="px-4 py-3 font-mono" style={{ color: 'var(--text-secondary)' }}>
                    {p.clientId}
                  </td>
                  <td className="px-4 py-3 font-semibold uppercase text-emerald-600 dark:text-emerald-400">
                    {p.defaultRole}
                  </td>
                  <td className="px-4 py-3 text-right">
                    <button
                      type="button"
                      onClick={() => deleteOidcMut.mutate(p.id)}
                      className="cursor-pointer rounded-lg p-1.5 hover:bg-rose-500/15 hover:text-rose-500"
                      style={{ color: 'var(--text-muted)' }}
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
