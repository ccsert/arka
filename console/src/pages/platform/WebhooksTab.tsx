import { useMemo, useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ChevronDown,
  ChevronRight,
  Globe,
  KeyRound,
  Pencil,
  Plus,
  RotateCcw,
  Send,
  Trash2,
  Webhook as WebhookIcon,
  X,
} from 'lucide-react';
import {
  createWebhook,
  deleteWebhook,
  listFormats,
  listWebhookDeliveries,
  listWebhookEvents,
  listWebhooks,
  replayWebhookDelivery,
  testWebhook,
  updateWebhook,
} from '../../client/sdk.gen';
import type { Repository, Webhook, WebhookEventCatalogEntry } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { CopyButton } from '../../components/ui/CopyButton';
import { CredentialStatusBadge } from '../../components/ui/CredentialStatusBadge';
import { EmptyState } from '../../components/ui/EmptyState';
import { FormatIcon } from '../../components/ui/FormatIcon';
import { TextInput } from '../../components/ui/Input';
import { Modal } from '../../components/ui/Modal';
import { AppSelect } from '../../components/ui/Select';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { AppSwitch } from '../../components/ui/Switch';
import { useToast } from '../../components/ui/Toast';
import { formatDate, unwrap, unwrapVoid } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import {
  buildCreateWebhookBody,
  buildUpdateWebhookBody,
  formatDeliveryPayload,
  normalizeUniqueStrings,
  validateWebhookForm,
  type WebhookFormState,
} from '../../lib/webhookPayloads';

const WILDCARD_PRESETS = ['*', 'asset.*', 'build.*', 'repository.*', 'security.*', 'migration_job.*'] as const;

function emptyFormState(): WebhookFormState {
  return {
    name: '',
    url: '',
    enabled: true,
    events: ['asset.published', 'build.promoted'],
    repositoryIds: [],
    formats: [],
    secret: '',
    clearSecret: false,
    headerRows: [],
    replaceHeaders: false,
    clearHeaders: false,
  };
}

function formFromWebhook(wh: Webhook): WebhookFormState {
  return {
    name: wh.name,
    url: wh.url,
    enabled: wh.enabled,
    events: [...(wh.events ?? [])],
    repositoryIds: [...(wh.repositoryIds ?? [])],
    formats: [...(wh.formats ?? [])],
    secret: '',
    clearSecret: false,
    headerRows: [],
    replaceHeaders: false,
    clearHeaders: false,
  };
}

export function WebhooksTab({ repositories }: { repositories: Repository[] }) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editingWebhook, setEditingWebhook] = useState<Webhook | null>(null);
  const [form, setForm] = useState<WebhookFormState>(emptyFormState);
  const [customEventInput, setCustomEventInput] = useState('');
  const [formError, setFormError] = useState('');

  const [selectedWhId, setSelectedWhId] = useState('');
  const [expandedDeliveryId, setExpandedDeliveryId] = useState('');
  const [pendingDelete, setPendingDelete] = useState<Webhook | null>(null);

  const webhooksQuery = useQuery({
    queryKey: ['webhooks'],
    queryFn: async () => unwrap(await listWebhooks()),
  });

  const catalogQuery = useQuery({
    queryKey: ['webhooks', 'events-catalog'],
    queryFn: async () => unwrap(await listWebhookEvents()),
  });

  const formatsQuery = useQuery({
    queryKey: ['formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const deliveriesQuery = useQuery({
    queryKey: ['webhooks', selectedWhId, 'deliveries'],
    enabled: Boolean(selectedWhId),
    queryFn: async () => unwrap(await listWebhookDeliveries({ path: { id: selectedWhId } })),
  });

  const webhooks = webhooksQuery.data?.items ?? [];
  const catalogEntries = useMemo(
    () => (catalogQuery.data?.items ?? []).filter((entry) => entry.action !== 'webhook.ping'),
    [catalogQuery.data?.items],
  );
  const catalogByCategory = useMemo(() => {
    const groups = new Map<string, WebhookEventCatalogEntry[]>();
    for (const entry of catalogEntries) {
      const list = groups.get(entry.category) ?? [];
      list.push(entry);
      groups.set(entry.category, list);
    }
    return Array.from(groups.entries());
  }, [catalogEntries]);

  const repoById = useMemo(
    () => new Map(repositories.map((repo) => [repo.id, repo])),
    [repositories],
  );

  const availableFormats = useMemo(() => {
    const names = new Set<string>();
    for (const f of formatsQuery.data?.items ?? []) {
      names.add(f.name.toLowerCase());
    }
    for (const r of repositories) {
      names.add(r.format.toLowerCase());
    }
    return Array.from(names).sort();
  }, [formatsQuery.data?.items, repositories]);

  const openCreate = () => {
    setEditingWebhook(null);
    setForm(emptyFormState());
    setCustomEventInput('');
    setFormError('');
    setDialogOpen(true);
  };

  const openEdit = (wh: Webhook) => {
    setEditingWebhook(wh);
    setForm(formFromWebhook(wh));
    setCustomEventInput('');
    setFormError('');
    setDialogOpen(true);
  };

  const saveMut = useMutation({
    mutationFn: async () => {
      if (editingWebhook) {
        return unwrap(
          await updateWebhook({
            path: { id: editingWebhook.id },
            body: buildUpdateWebhookBody(form),
          }),
        );
      }
      return unwrap(
        await createWebhook({
          body: buildCreateWebhookBody(form),
        }),
      );
    },
    onSuccess: () => {
      setDialogOpen(false);
      setEditingWebhook(null);
      setFormError('');
      toast.success(editingWebhook ? t('toast.updated') : t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['webhooks'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const toggleEnabledMut = useMutation({
    mutationFn: async ({ id, enabled }: { id: string; enabled: boolean }) =>
      unwrap(await updateWebhook({ path: { id }, body: { enabled } })),
    onSuccess: () => {
      toast.success(t('toast.updated'));
      void qc.invalidateQueries({ queryKey: ['webhooks'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteWebhook({ path: { id } })),
    onSuccess: (_data, deletedId) => {
      setPendingDelete(null);
      if (selectedWhId === deletedId) setSelectedWhId('');
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['webhooks'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const pingMut = useMutation({
    mutationFn: async (id: string) => unwrap(await testWebhook({ path: { id } })),
    onSuccess: (delivery, webhookId) => {
      setSelectedWhId(webhookId);
      setExpandedDeliveryId(delivery.id);
      if (delivery.success) {
        toast.success(
          t('platform.whPingSuccess', {
            status: String(delivery.statusCode),
            ms: String(delivery.durationMs),
          }),
        );
      } else {
        toast.error(
          delivery.errorMessage ||
            t('platform.whPingFailed', { status: String(delivery.statusCode) }),
        );
      }
      void qc.invalidateQueries({ queryKey: ['webhooks', webhookId, 'deliveries'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const replayMut = useMutation({
    mutationFn: async (id: string) => unwrap(await replayWebhookDelivery({ path: { id } })),
    onSuccess: (delivery) => {
      setExpandedDeliveryId(delivery.id);
      toast.success(t('toast.replayed'));
      void qc.invalidateQueries({ queryKey: ['webhooks', selectedWhId, 'deliveries'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const toggleEvent = (action: string) => {
    setFormError('');
    setForm((prev) => ({
      ...prev,
      events: prev.events.includes(action)
        ? prev.events.filter((x) => x !== action)
        : [...prev.events, action],
    }));
  };

  const addCustomEvent = () => {
    const trimmed = customEventInput.trim();
    if (!trimmed) return;
    setFormError('');
    setForm((prev) => ({
      ...prev,
      events: normalizeUniqueStrings([...prev.events, trimmed]),
    }));
    setCustomEventInput('');
  };

  const addScopedRepo = (repoId: string) => {
    if (!repoId || form.repositoryIds.includes(repoId)) return;
    setForm((prev) => ({ ...prev, repositoryIds: [...prev.repositoryIds, repoId] }));
  };

  const removeScopedRepo = (repoId: string) => {
    setForm((prev) => ({
      ...prev,
      repositoryIds: prev.repositoryIds.filter((id) => id !== repoId),
    }));
  };

  const addScopedFormat = (fmt: string) => {
    if (!fmt || form.formats.includes(fmt)) return;
    setForm((prev) => ({ ...prev, formats: [...prev.formats, fmt] }));
  };

  const removeScopedFormat = (fmt: string) => {
    setForm((prev) => ({
      ...prev,
      formats: prev.formats.filter((f) => f !== fmt),
    }));
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    const err = validateWebhookForm(form, Boolean(editingWebhook));
    if (err === 'missing_name' || err === 'missing_url') return;
    if (err === 'missing_events') {
      setFormError(t('platform.whEventsRequired'));
      return;
    }
    if (err === 'invalid_header_row') {
      setFormError(t('platform.whHeaderRowInvalid'));
      return;
    }
    if (err === 'duplicate_header_key') {
      setFormError(t('platform.whHeaderKeyDuplicate'));
      return;
    }
    setFormError('');
    saveMut.mutate();
  };

  const selectedWebhook = webhooks.find((w) => w.id === selectedWhId) ?? null;

  return (
    <div className="max-w-5xl space-y-4 px-6 py-5">
      <section
        className="overflow-hidden rounded-lg border"
        style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
      >
        <div
          className="flex flex-wrap items-center justify-between gap-2 border-b px-5 py-2.5"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
            <WebhookIcon className="h-3.5 w-3.5" />
            {t('platform.whTitle')} ({webhooks.length})
          </span>
          <Button size="sm" variant="primary" onClick={openCreate}>
            <Plus className="h-3.5 w-3.5" />
            {t('platform.whAdd')}
          </Button>
        </div>

        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {webhooks.length === 0 ? (
            <EmptyState compact icon={<WebhookIcon className="h-4 w-4" />} title={t('platform.noWebhooks')} />
          ) : (
            webhooks.map((wh) => {
              const eventList = wh.events ?? [];
              const repoIds = wh.repositoryIds ?? [];
              const formatList = wh.formats ?? [];
              const headerNames = wh.headerNames ?? [];
              return (
                <div
                  key={wh.id}
                  className="lin-row flex flex-wrap items-start justify-between gap-3 px-5 py-3.5 text-xs"
                  style={{ borderColor: 'var(--border-subtle)' }}
                >
                  <div className="min-w-0 flex-1 space-y-1.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {wh.name}
                      </span>
                      <StatusBadge tone={wh.enabled ? 'success' : 'neutral'} dot={false}>
                        {wh.enabled ? t('common.enabled') : t('common.disabled')}
                      </StatusBadge>
                      <CredentialStatusBadge
                        configured={wh.hasSecret}
                        label={t('cred.hmacSecretEncrypted')}
                        unconfiguredLabel={t('cred.hmacUnconfigured')}
                        size="xs"
                      />
                      {headerNames.length > 0 && (
                        <span
                          className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[10px]"
                          style={{
                            borderColor: 'var(--border-subtle)',
                            backgroundColor: 'var(--bg-subtle)',
                            color: 'var(--text-secondary)',
                          }}
                          title={headerNames.join(', ')}
                        >
                          <KeyRound className="h-2.5 w-2.5" />
                          {t('platform.whHeadersCount', { count: String(headerNames.length) })}
                        </span>
                      )}
                    </div>

                    <div className="flex items-center gap-1 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      <span className="truncate">{wh.url}</span>
                      <CopyButton value={wh.url} />
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
                      {eventList.map((ev) => (
                        <span
                          key={ev}
                          className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
                          style={{
                            borderColor: 'var(--border-subtle)',
                            backgroundColor: 'var(--bg-subtle)',
                            color: 'var(--text-secondary)',
                          }}
                        >
                          {ev}
                        </span>
                      ))}
                      {repoIds.length === 0 && formatList.length === 0 ? (
                        <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          · {t('platform.whScopeAll')}
                        </span>
                      ) : (
                        <>
                          {repoIds.map((id) => (
                            <span
                              key={id}
                              className="rounded border px-1.5 py-0.5 text-[10px]"
                              style={{
                                borderColor: 'var(--accent)',
                                backgroundColor: 'var(--accent-soft)',
                                color: 'var(--accent-text)',
                              }}
                            >
                              {repoById.get(id)?.name ?? id.slice(0, 8)}
                            </span>
                          ))}
                          {formatList.map((fmt) => (
                            <span
                              key={fmt}
                              className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[10px]"
                              style={{
                                borderColor: 'var(--border-subtle)',
                                backgroundColor: 'var(--bg-subtle)',
                                color: 'var(--text-primary)',
                              }}
                            >
                              <FormatIcon format={fmt} size="sm" />
                              {fmt}
                            </span>
                          ))}
                        </>
                      )}
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    <AppSwitch
                      checked={wh.enabled}
                      disabled={toggleEnabledMut.isPending}
                      onCheckedChange={(checked) =>
                        toggleEnabledMut.mutate({ id: wh.id, enabled: checked })
                      }
                      ariaLabel={wh.enabled ? t('common.disable') : t('common.enable')}
                    />
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={pingMut.isPending}
                      onClick={() => pingMut.mutate(wh.id)}
                    >
                      <Send className="h-3 w-3" />
                      {t('platform.whTest')}
                    </Button>
                    <Button size="sm" variant="secondary" onClick={() => openEdit(wh)}>
                      <Pencil className="h-3 w-3" />
                      {t('common.edit')}
                    </Button>
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => setSelectedWhId(selectedWhId === wh.id ? '' : wh.id)}
                    >
                      {t('platform.whDeliveries')}
                    </Button>
                    <button
                      type="button"
                      onClick={() => setPendingDelete(wh)}
                      className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                      style={{ color: 'var(--text-muted)' }}
                      title={t('common.delete')}
                      aria-label={t('common.delete')}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              );
            })
          )}
        </div>

        {selectedWhId && (
          <div
            className="border-t px-5 py-4"
            style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
          >
            <div
              className="mb-2.5 flex items-center justify-between text-xs font-medium"
              style={{ color: 'var(--text-secondary)' }}
            >
              <span>
                {t('platform.whDeliveries')}
                {selectedWebhook ? ` · ${selectedWebhook.name}` : ''}
              </span>
              <button
                type="button"
                onClick={() => setSelectedWhId('')}
                aria-label={t('common.close')}
                title={t('common.close')}
                className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>

            {(deliveriesQuery.data?.items ?? []).length === 0 ? (
              <div className="py-4 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('platform.whNoDeliveries')}
              </div>
            ) : (
              <div
                className="divide-y rounded-md border"
                style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
              >
                {(deliveriesQuery.data?.items ?? []).map((d) => {
                  const isExpanded = expandedDeliveryId === d.id;
                  const formattedPayload = isExpanded ? formatDeliveryPayload(d.payload) : '';
                  return (
                    <div key={d.id} style={{ borderColor: 'var(--border-subtle)' }}>
                      <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs">
                        <div className="flex min-w-0 flex-wrap items-center gap-2">
                          <button
                            type="button"
                            onClick={() => setExpandedDeliveryId(isExpanded ? '' : d.id)}
                            className="inline-flex cursor-pointer items-center gap-1 font-mono"
                            style={{ color: 'var(--text-primary)' }}
                            aria-expanded={isExpanded}
                          >
                            {isExpanded ? (
                              <ChevronDown className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                            ) : (
                              <ChevronRight className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                            )}
                            {d.eventAction}
                          </button>
                          <span
                            className="tabular-nums font-medium"
                            style={{
                              color: d.success ? 'var(--status-success-text)' : 'var(--status-danger-text)',
                            }}
                          >
                            HTTP {d.statusCode} ({d.durationMs}ms)
                          </span>
                          {!d.success && d.errorMessage && (
                            <span
                              className="truncate text-[11px]"
                              style={{ color: 'var(--status-danger-text)' }}
                              title={d.errorMessage}
                            >
                              {d.errorMessage}
                            </span>
                          )}
                        </div>
                        <div className="flex items-center gap-2">
                          <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {formatDate(d.createdAt)}
                          </span>
                          <Button
                            size="sm"
                            variant="ghost"
                            disabled={replayMut.isPending}
                            onClick={() => replayMut.mutate(d.id)}
                          >
                            <RotateCcw className="h-3 w-3" /> {t('platform.whReplay')}
                          </Button>
                        </div>
                      </div>

                      {isExpanded && (
                        <div
                          className="border-t px-3 py-2.5"
                          style={{
                            borderColor: 'var(--border-subtle)',
                            backgroundColor: 'var(--bg-subtle)',
                          }}
                        >
                          <div className="mb-1.5 flex items-center justify-between text-[11px]">
                            <span style={{ color: 'var(--text-muted)' }}>{t('platform.whPayload')}</span>
                            <CopyButton value={formattedPayload} />
                          </div>
                          <pre
                            className="max-h-56 overflow-auto rounded border p-2.5 font-mono text-[11px] leading-relaxed"
                            style={{
                              borderColor: 'var(--border-subtle)',
                              backgroundColor: 'var(--bg-surface)',
                              color: 'var(--text-primary)',
                            }}
                          >
                            {formattedPayload}
                          </pre>
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </section>

      {/* Create / Edit Webhook Modal */}
      <Modal
        open={dialogOpen}
        onOpenChange={(open) => {
          setDialogOpen(open);
          if (!open) setFormError('');
        }}
        title={editingWebhook ? t('platform.whEdit') : t('platform.whAdd')}
        size="lg"
      >
        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-2">
            <TextInput
              label={t('platform.whName')}
              value={form.name}
              onChange={(v) => setForm((prev) => ({ ...prev, name: v }))}
              required
              placeholder="ci-release-hook"
            />
            <div className="flex items-end pb-1">
              <AppSwitch
                checked={form.enabled}
                onCheckedChange={(checked) => setForm((prev) => ({ ...prev, enabled: checked }))}
                label={t('common.enabled')}
                description={t('platform.whEnabledHint')}
              />
            </div>
          </div>

          <TextInput
            label={t('platform.whTargetUrl')}
            type="url"
            value={form.url}
            onChange={(v) => setForm((prev) => ({ ...prev, url: v }))}
            required
            placeholder="https://ci.example.com/hooks/arka"
            leftIcon={<Globe className="h-3.5 w-3.5" />}
          />

          {/* Event Subscriptions */}
          <div className="space-y-2">
            <div className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('platform.whEventsLabel')}
            </div>

            <div className="flex flex-wrap gap-1.5">
              {WILDCARD_PRESETS.map((ev) => {
                const selected = form.events.includes(ev);
                return (
                  <button
                    key={ev}
                    type="button"
                    onClick={() => toggleEvent(ev)}
                    className="cursor-pointer rounded-md border px-2 py-1 font-mono text-[11px] transition-colors"
                    style={{
                      borderColor: selected ? 'var(--accent)' : 'var(--border-subtle)',
                      backgroundColor: selected ? 'var(--accent-soft)' : 'var(--bg-subtle)',
                      color: selected ? 'var(--accent-text)' : 'var(--text-secondary)',
                    }}
                  >
                    {ev}
                  </button>
                );
              })}
            </div>

            {catalogByCategory.length > 0 && (
              <div
                className="max-h-44 space-y-2 overflow-y-auto rounded-md border p-2.5"
                style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
              >
                {catalogByCategory.map(([category, entries]) => (
                  <div key={category} className="space-y-1">
                    <div
                      className="text-[10px] font-semibold uppercase tracking-wider"
                      style={{ color: 'var(--text-muted)' }}
                    >
                      {category}
                    </div>
                    <div className="flex flex-wrap gap-1">
                      {entries.map((entry) => {
                        const selected = form.events.includes(entry.action);
                        return (
                          <button
                            key={entry.action}
                            type="button"
                            onClick={() => toggleEvent(entry.action)}
                            title={entry.description}
                            className="cursor-pointer rounded border px-1.5 py-0.5 font-mono text-[11px] transition-colors"
                            style={{
                              borderColor: selected ? 'var(--accent)' : 'var(--border-subtle)',
                              backgroundColor: selected ? 'var(--accent-soft)' : 'var(--bg-surface)',
                              color: selected ? 'var(--accent-text)' : 'var(--text-secondary)',
                            }}
                          >
                            {entry.action}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                ))}
              </div>
            )}

            <div className="flex items-end gap-2">
              <div className="flex-1">
                <TextInput
                  label={t('platform.whCustomEvent')}
                  value={customEventInput}
                  onChange={setCustomEventInput}
                  placeholder="migration_cutover.*"
                />
              </div>
              <Button type="button" size="sm" variant="secondary" onClick={addCustomEvent}>
                <Plus className="h-3.5 w-3.5" />
                {t('common.add')}
              </Button>
            </div>
          </div>

          {/* Repository & Format Scopes */}
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-1.5">
              <AppSelect
                label={t('platform.whScopeRepos')}
                value="__pick__"
                onValueChange={(v) => {
                  if (v !== '__pick__') addScopedRepo(v);
                }}
                searchable
                options={[
                  { value: '__pick__', label: t('platform.whAddRepoScope') },
                  ...repositories
                    .filter((r) => !form.repositoryIds.includes(r.id))
                    .map((r) => ({ value: r.id, label: `${r.name} (${r.format})` })),
                ]}
              />
              {form.repositoryIds.length > 0 && (
                <div className="flex flex-wrap gap-1">
                  {form.repositoryIds.map((id) => (
                    <span
                      key={id}
                      className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px]"
                      style={{
                        borderColor: 'var(--border-subtle)',
                        backgroundColor: 'var(--bg-subtle)',
                        color: 'var(--text-primary)',
                      }}
                    >
                      {repoById.get(id)?.name ?? id.slice(0, 8)}
                      <button
                        type="button"
                        onClick={() => removeScopedRepo(id)}
                        className="cursor-pointer opacity-70 hover:opacity-100"
                        aria-label={t('common.delete')}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </span>
                  ))}
                </div>
              )}
            </div>

            <div className="space-y-1.5">
              <AppSelect
                label={t('platform.whScopeFormats')}
                value="__pick__"
                onValueChange={(v) => {
                  if (v !== '__pick__') addScopedFormat(v);
                }}
                searchable
                options={[
                  { value: '__pick__', label: t('platform.whAddFormatScope') },
                  ...availableFormats
                    .filter((f) => !form.formats.includes(f))
                    .map((f) => ({ value: f, label: f })),
                ]}
              />
              {form.formats.length > 0 && (
                <div className="flex flex-wrap gap-1">
                  {form.formats.map((fmt) => (
                    <span
                      key={fmt}
                      className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[11px]"
                      style={{
                        borderColor: 'var(--border-subtle)',
                        backgroundColor: 'var(--bg-subtle)',
                        color: 'var(--text-primary)',
                      }}
                    >
                      <FormatIcon format={fmt} size="sm" />
                      {fmt}
                      <button
                        type="button"
                        onClick={() => removeScopedFormat(fmt)}
                        className="cursor-pointer opacity-70 hover:opacity-100"
                        aria-label={t('common.delete')}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </span>
                  ))}
                </div>
              )}
            </div>
          </div>

          {/* HMAC Secret */}
          <div className="space-y-2">
            <TextInput
              label={t('platform.whSecret')}
              type="password"
              value={form.secret}
              disabled={form.clearSecret}
              onChange={(v) => setForm((prev) => ({ ...prev, secret: v }))}
              placeholder={editingWebhook?.hasSecret ? t('platform.whSecretKeepHint') : '••••••••'}
            />
            {editingWebhook?.hasSecret && (
              <AppSwitch
                checked={form.clearSecret}
                onCheckedChange={(checked) =>
                  setForm((prev) => ({ ...prev, clearSecret: checked, secret: checked ? '' : prev.secret }))
                }
                label={t('platform.whClearSecret')}
              />
            )}
          </div>

          {/* Custom Headers */}
          <div
            className="space-y-2 rounded-md border p-3"
            style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                {t('platform.whHeadersLabel')}
              </span>
              {(!editingWebhook || (form.replaceHeaders && !form.clearHeaders)) && (
                <Button
                  type="button"
                  size="sm"
                  variant="secondary"
                  onClick={() =>
                    setForm((prev) => ({
                      ...prev,
                      headerRows: [...prev.headerRows, { key: '', value: '' }],
                    }))
                  }
                >
                  <Plus className="h-3 w-3" />
                  {t('platform.whAddHeader')}
                </Button>
              )}
            </div>

            {editingWebhook && (
              <div className="space-y-2">
                {editingWebhook.headerNames.length > 0 && (
                  <div className="flex flex-wrap items-center gap-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    <span>{t('platform.whExistingHeaders')}:</span>
                    {editingWebhook.headerNames.map((name) => (
                      <span
                        key={name}
                        className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
                        style={{
                          borderColor: 'var(--border-subtle)',
                          backgroundColor: 'var(--bg-surface)',
                          color: 'var(--text-secondary)',
                        }}
                      >
                        {name}
                      </span>
                    ))}
                  </div>
                )}
                <div className="flex flex-wrap gap-4">
                  <AppSwitch
                    checked={form.replaceHeaders}
                    disabled={form.clearHeaders}
                    onCheckedChange={(checked) =>
                      setForm((prev) => ({
                        ...prev,
                        replaceHeaders: checked,
                        headerRows:
                          checked && prev.headerRows.length === 0
                            ? [{ key: '', value: '' }]
                            : prev.headerRows,
                      }))
                    }
                    label={t('platform.whReplaceHeaders')}
                  />
                  {editingWebhook.headerNames.length > 0 && (
                    <AppSwitch
                      checked={form.clearHeaders}
                      onCheckedChange={(checked) =>
                        setForm((prev) => ({
                          ...prev,
                          clearHeaders: checked,
                          replaceHeaders: checked ? false : prev.replaceHeaders,
                        }))
                      }
                      label={t('platform.whClearHeaders')}
                    />
                  )}
                </div>
              </div>
            )}

            {(!editingWebhook || (form.replaceHeaders && !form.clearHeaders)) &&
              form.headerRows.map((row, idx) => (
                <div key={idx} className="flex items-center gap-2">
                  <div className="flex-1">
                    <TextInput
                      value={row.key}
                      onChange={(v) =>
                        setForm((prev) => ({
                          ...prev,
                          headerRows: prev.headerRows.map((r, i) => (i === idx ? { ...r, key: v } : r)),
                        }))
                      }
                      placeholder="Authorization"
                    />
                  </div>
                  <div className="flex-1">
                    <TextInput
                      type="password"
                      value={row.value}
                      onChange={(v) =>
                        setForm((prev) => ({
                          ...prev,
                          headerRows: prev.headerRows.map((r, i) => (i === idx ? { ...r, value: v } : r)),
                        }))
                      }
                      placeholder="Bearer ••••••••"
                    />
                  </div>
                  <button
                    type="button"
                    onClick={() =>
                      setForm((prev) => ({
                        ...prev,
                        headerRows: prev.headerRows.filter((_, i) => i !== idx),
                      }))
                    }
                    className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
                    style={{ color: 'var(--text-muted)' }}
                    aria-label={t('common.delete')}
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))}
          </div>

          {formError && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {formError}
            </div>
          )}

          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={saveMut.isPending}>
              {editingWebhook ? t('common.save') : t('platform.whAdd')}
            </Button>
          </div>
        </form>
      </Modal>

      <ConfirmDialog
        open={Boolean(pendingDelete)}
        onOpenChange={(open) => {
          if (!open) setPendingDelete(null);
        }}
        title={t('confirm.deleteWebhookTitle')}
        description={t('confirm.deleteWebhookDesc')}
        targetName={pendingDelete?.name}
        confirmLabel={t('common.delete')}
        loading={deleteMut.isPending}
        onConfirm={() => {
          if (pendingDelete) deleteMut.mutate(pendingDelete.id);
        }}
      />
    </div>
  );
}
