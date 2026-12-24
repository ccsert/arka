import { useState, type FormEvent } from 'react';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  CheckCircle2,
  KeyRound,
  Pencil,
  Plus,
  ShieldCheck,
  Terminal,
  Trash2,
  XCircle,
} from 'lucide-react';
import {
  createWorkloadOidcProvider,
  deleteWorkloadOidcProvider,
  listWorkloadOidcProviders,
  updateWorkloadOidcProvider,
} from '../../client/sdk.gen';
import type { User, WorkloadOidcProvider } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { CopyButton } from '../../components/ui/CopyButton';
import { EmptyState } from '../../components/ui/EmptyState';
import { ErrorState } from '../../components/ui/ErrorState';
import { TextInput } from '../../components/ui/Input';
import { Modal } from '../../components/ui/Modal';
import { NumberInput } from '../../components/ui/NumberInput';
import { SectionToolbar } from '../../components/ui/SectionToolbar';
import { AppSelect } from '../../components/ui/Select';
import { AppSwitch } from '../../components/ui/Switch';
import { TableSkeleton } from '../../components/ui/TableSkeleton';
import { useToast } from '../../components/ui/Toast';
import { unwrap, unwrapVoid } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import {
  WORKLOAD_OIDC_PRESETS,
  buildCreateWorkloadOidcBody,
  buildUpdateWorkloadOidcBody,
  buildWorkloadExchangeSnippet,
  hasConcreteWorkloadIdentityConstraint,
  type ClaimRow,
  type WorkloadOidcPreset,
} from '../../lib/v11Payloads';

export function WorkloadOidcTab({ users }: { users: User[] }) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [dialogOpen, setDialogOpen] = useState(false);
  const [editing, setEditing] = useState<WorkloadOidcProvider | null>(null);
  const [snippetProvider, setSnippetProvider] = useState<WorkloadOidcProvider | null>(null);
  const [pendingDelete, setPendingDelete] = useState<WorkloadOidcProvider | null>(null);

  const providersQuery = useQuery({
    queryKey: ['workload-oidc', 'providers'],
    queryFn: async () => unwrap(await listWorkloadOidcProviders()),
  });

  const deleteMut = useMutation({
    mutationFn: async (id: string) =>
      unwrapVoid(await deleteWorkloadOidcProvider({ path: { id } })),
    onSuccess: () => {
      setPendingDelete(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['workload-oidc', 'providers'] });
    },
    onError: (err) => {
      setPendingDelete(null);
      toast.apiError(err);
    },
  });

  const providers = providersQuery.data?.items ?? [];
  const userById = new Map(users.map((u) => [u.id, u]));

  const openCreate = () => {
    setEditing(null);
    setDialogOpen(true);
  };

  const openEdit = (provider: WorkloadOidcProvider) => {
    setEditing(provider);
    setDialogOpen(true);
  };

  const origin =
    typeof window !== 'undefined' && window.location?.origin
      ? window.location.origin
      : 'https://registry.example.org';

  return (
    <Tabs.Content value="workload-oidc">
      <SectionToolbar
        subtitle={t('woidc.subtitle')}
        actions={
          providers.length > 0 ? (
            <Button size="sm" variant="primary" onClick={openCreate}>
              <Plus className="h-3.5 w-3.5" />
              {t('woidc.new')}
            </Button>
          ) : undefined
        }
      />

      {providersQuery.isError ? (
        <ErrorState error={providersQuery.error} onRetry={() => void providersQuery.refetch()} />
      ) : (
        <div className="lin-records overflow-x-auto">
          <table className="w-full text-left text-[13px]">
            <thead
              className="border-b text-[11px] font-medium uppercase tracking-wider"
              style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
            >
              <tr>
                <th className="whitespace-nowrap px-6 py-2.5">{t('woidc.fieldName')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('woidc.fieldIssuer')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('woidc.fieldPrincipal')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('woidc.fieldScopes')}</th>
                <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {providersQuery.isLoading ? (
                <TableSkeleton rows={3} columns={5} />
              ) : providers.length === 0 ? (
                <tr>
                  <td colSpan={5}>
                    <EmptyState
                      icon={<ShieldCheck className="h-4 w-4" />}
                      title={t('woidc.empty')}
                      description={t('woidc.emptyHint')}
                      action={
                        <Button size="sm" variant="primary" onClick={openCreate}>
                          <Plus className="h-3.5 w-3.5" />
                          {t('woidc.new')}
                        </Button>
                      }
                    />
                  </td>
                </tr>
              ) : (
                providers.map((p) => {
                  const mappedUser = userById.get(p.principalUserId);
                  const claims = Object.entries(p.claimMatches ?? {});
                  return (
                    <tr key={p.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                      <td className="px-6 py-3">
                        <div className="flex items-center gap-2">
                          <KeyRound className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
                          <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                            {p.name}
                          </span>
                          <span
                            className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] font-medium"
                            style={
                              p.enabled
                                ? {
                                    backgroundColor: 'var(--status-success-bg)',
                                    borderColor: 'var(--status-success-border)',
                                    color: 'var(--status-success-text)',
                                  }
                                : {
                                    backgroundColor: 'var(--bg-subtle)',
                                    borderColor: 'var(--border-subtle)',
                                    color: 'var(--text-muted)',
                                  }
                            }
                          >
                            {p.enabled ? (
                              <CheckCircle2 className="h-2.5 w-2.5" />
                            ) : (
                              <XCircle className="h-2.5 w-2.5" />
                            )}
                            {p.enabled ? t('woidc.enabledBadge') : t('woidc.disabledBadge')}
                          </span>
                        </div>
                        <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          <span className="break-all">aud: {p.audience}</span>
                          <span className="whitespace-nowrap">TTL ≤ {p.maxTtlSeconds}s</span>
                        </div>
                      </td>
                      <td data-label={t('woidc.fieldIssuer')} className="px-4 py-3 text-xs">
                        <div className="font-mono" style={{ color: 'var(--text-primary)' }}>
                          {p.issuerUrl}
                        </div>
                        {p.subjectPattern && (
                          <div className="mt-0.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            sub: {p.subjectPattern}
                          </div>
                        )}
                        {claims.length > 0 && (
                          <div className="mt-1 flex flex-wrap gap-1">
                            {claims.map(([k, v]) => (
                              <span
                                key={k}
                                className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
                                style={{
                                  borderColor: 'var(--border-subtle)',
                                  backgroundColor: 'var(--bg-subtle)',
                                  color: 'var(--text-secondary)',
                                }}
                              >
                                {k}={v}
                              </span>
                            ))}
                          </div>
                        )}
                      </td>
                      <td data-label={t('woidc.fieldPrincipal')} className="px-4 py-3 text-xs">
                        <span className="font-mono" style={{ color: 'var(--text-primary)' }}>
                          {mappedUser ? mappedUser.username : p.principalUserId}
                        </span>
                      </td>
                      <td data-label={t('woidc.fieldScopes')} className="px-4 py-3">
                        <div className="flex flex-wrap gap-1">
                          {(p.scopes ?? []).map((sc) => (
                            <span
                              key={sc}
                              className="rounded border px-1.5 py-0.5 font-mono text-[11px]"
                              style={{
                                borderColor: 'var(--border-subtle)',
                                backgroundColor: 'var(--accent-soft)',
                                color: 'var(--accent-text)',
                              }}
                            >
                              {sc}
                            </span>
                          ))}
                        </div>
                      </td>
                      <td className="px-6 py-3 text-right">
                        <div className="inline-flex items-center gap-1.5">
                          <Button
                            size="sm"
                            variant="secondary"
                            onClick={() => setSnippetProvider(p)}
                          >
                            <Terminal className="h-3 w-3" />
                            {t('woidc.snippetBtn')}
                          </Button>
                          <button
                            type="button"
                            onClick={() => openEdit(p)}
                            className="cursor-pointer rounded p-1.5 transition-colors hover:bg-[var(--bg-hover)]"
                            style={{ color: 'var(--text-muted)' }}
                            title={t('woidc.edit')}
                            aria-label={t('woidc.edit')}
                          >
                            <Pencil className="h-3.5 w-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => setPendingDelete(p)}
                            className="cursor-pointer rounded p-1.5 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                            style={{ color: 'var(--text-muted)' }}
                            title={t('common.delete')}
                            aria-label={t('common.delete')}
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
        </div>
      )}

      <WorkloadOidcDialog
        key={editing?.id ?? 'create'}
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        initial={editing}
        users={users}
        onSaved={() => {
          setDialogOpen(false);
          toast.success(editing ? t('toast.saved') : t('toast.created'));
          void qc.invalidateQueries({ queryKey: ['workload-oidc', 'providers'] });
        }}
      />

      <Modal
        open={Boolean(snippetProvider)}
        onOpenChange={(open) => {
          if (!open) setSnippetProvider(null);
        }}
        title={snippetProvider ? t('woidc.snippetTitle', { name: snippetProvider.name }) : ''}
        size="lg"
      >
        {snippetProvider && (
          <div className="space-y-3">
            <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('woidc.snippetHint')}
            </p>
            <div
              className="relative rounded-md border p-3 font-mono text-xs"
              style={{
                borderColor: 'var(--border-subtle)',
                backgroundColor: 'var(--bg-subtle)',
                color: 'var(--text-primary)',
              }}
            >
              <div className="absolute right-2 top-2">
                <CopyButton value={buildWorkloadExchangeSnippet(snippetProvider.name, origin)} />
              </div>
              <pre className="overflow-x-auto pr-10 leading-relaxed">
                {buildWorkloadExchangeSnippet(snippetProvider.name, origin)}
              </pre>
            </div>
          </div>
        )}
      </Modal>

      <ConfirmDialog
        open={Boolean(pendingDelete)}
        onOpenChange={(open) => {
          if (!open) setPendingDelete(null);
        }}
        title={t('woidc.deleteTitle')}
        description={t('woidc.deleteDesc')}
        targetName={pendingDelete?.name}
        confirmLabel={t('common.delete')}
        loading={deleteMut.isPending}
        onConfirm={() => {
          if (pendingDelete) deleteMut.mutate(pendingDelete.id);
        }}
      />
    </Tabs.Content>
  );
}

function WorkloadOidcDialog({
  open,
  onOpenChange,
  initial,
  users,
  onSaved,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  initial: WorkloadOidcProvider | null;
  users: User[];
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const isEdit = Boolean(initial);

  const [name, setName] = useState(initial?.name ?? '');
  const [issuerUrl, setIssuerUrl] = useState(initial?.issuerUrl ?? '');
  const [audience, setAudience] = useState(initial?.audience ?? 'arka');
  const [jwksUrl, setJwksUrl] = useState(initial?.jwksUrl ?? '');
  const [subjectPattern, setSubjectPattern] = useState(initial?.subjectPattern ?? '');
  const [claims, setClaims] = useState<ClaimRow[]>(() =>
    Object.entries(initial?.claimMatches ?? {}).map(([key, value]) => ({ key, value })),
  );
  const [principalUserId, setPrincipalUserId] = useState(
    initial?.principalUserId ?? users[0]?.id ?? '',
  );
  const [allowRead, setAllowRead] = useState(
    initial ? (initial.scopes ?? []).includes('read') : true,
  );
  const [allowWrite, setAllowWrite] = useState(
    initial ? (initial.scopes ?? []).includes('write') : false,
  );
  const [maxTtlSeconds, setMaxTtlSeconds] = useState(initial?.maxTtlSeconds ?? 900);
  const [enabled, setEnabled] = useState(initial ? initial.enabled : true);
  const [formError, setFormError] = useState('');

  const applyPreset = (preset: WorkloadOidcPreset) => {
    setName(preset.name);
    setIssuerUrl(preset.issuerUrl);
    setAudience(preset.audience);
    setSubjectPattern(preset.subjectPattern);
    setClaims(preset.claims.map((c) => ({ ...c })));
    setFormError('');
  };

  const saveMut = useMutation({
    mutationFn: async () => {
      const scopes: Array<'read' | 'write'> = [];
      if (allowRead) scopes.push('read');
      if (allowWrite) scopes.push('write');
      const payload = {
        name,
        issuerUrl,
        audience,
        jwksUrl,
        subjectPattern,
        claims,
        principalUserId,
        scopes,
        maxTtlSeconds,
        enabled,
      };
      if (isEdit && initial) {
        return unwrap(
          await updateWorkloadOidcProvider({
            path: { id: initial.id },
            body: buildUpdateWorkloadOidcBody(payload),
          }),
        );
      }
      return unwrap(
        await createWorkloadOidcProvider({
          body: buildCreateWorkloadOidcBody(payload),
        }),
      );
    },
    onSuccess: () => onSaved(),
    onError: (err) => setFormError(err.message),
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setFormError('');
    if (!principalUserId) {
      setFormError(t('woidc.errPrincipal'));
      return;
    }
    if (!allowRead && !allowWrite) {
      setFormError(t('woidc.errScopes'));
      return;
    }
    if (!hasConcreteWorkloadIdentityConstraint(subjectPattern, claims)) {
      setFormError(t('woidc.errConstraint'));
      return;
    }
    saveMut.mutate();
  };

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={isEdit ? t('woidc.edit') : t('woidc.new')}
      size="lg"
    >
      <form onSubmit={handleSubmit} className="space-y-3.5">
        {!isEdit && (
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
              {t('woidc.presets')}:
            </span>
            {WORKLOAD_OIDC_PRESETS.map((preset) => (
              <Button
                key={preset.id}
                type="button"
                size="sm"
                variant="secondary"
                onClick={() => applyPreset(preset)}
              >
                {preset.id === 'github'
                  ? t('woidc.presetGithub')
                  : preset.id === 'gitlab'
                    ? t('woidc.presetGitlab')
                    : t('woidc.presetK8s')}
              </Button>
            ))}
          </div>
        )}

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <TextInput
            label={t('woidc.fieldName')}
            value={name}
            onChange={setName}
            required
            placeholder="github-actions-main"
          />
          <TextInput
            label={t('woidc.fieldAudience')}
            value={audience}
            onChange={setAudience}
            required
            placeholder="arka"
          />
        </div>

        <TextInput
          label={t('woidc.fieldIssuer')}
          type="url"
          value={issuerUrl}
          onChange={setIssuerUrl}
          required
          placeholder="https://token.actions.githubusercontent.com"
        />

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <AppSelect
            searchable
            label={t('woidc.fieldPrincipal')}
            value={principalUserId}
            onValueChange={setPrincipalUserId}
            options={users.map((u) => ({
              value: u.id,
              label: u.username,
              description: u.role,
            }))}
          />
          <NumberInput
            label={t('woidc.fieldMaxTtl')}
            value={maxTtlSeconds}
            onChange={setMaxTtlSeconds}
            min={60}
            max={3600}
            step={60}
          />
        </div>

        <TextInput
          label={t('woidc.fieldSubject')}
          value={subjectPattern}
          onChange={setSubjectPattern}
          placeholder="repo:org/repo:ref:refs/heads/main"
          hint={t('woidc.fieldSubjectHint')}
        />

        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('woidc.fieldClaims')}
            </span>
            <Button
              type="button"
              size="sm"
              variant="secondary"
              onClick={() => setClaims((prev) => [...prev, { key: '', value: '' }])}
            >
              <Plus className="h-3 w-3" />
              {t('woidc.addClaim')}
            </Button>
          </div>
          {claims.map((row, idx) => (
            <div key={idx} className="grid grid-cols-12 gap-2">
              <div className="col-span-5">
                <TextInput
                  value={row.key}
                  onChange={(v) =>
                    setClaims((prev) => prev.map((r, i) => (i === idx ? { ...r, key: v } : r)))
                  }
                  placeholder={t('woidc.claimKeyPlaceholder')}
                />
              </div>
              <div className="col-span-6">
                <TextInput
                  value={row.value}
                  onChange={(v) =>
                    setClaims((prev) => prev.map((r, i) => (i === idx ? { ...r, value: v } : r)))
                  }
                  placeholder={t('woidc.claimValPlaceholder')}
                />
              </div>
              <div className="col-span-1 flex items-center justify-end">
                <button
                  type="button"
                  onClick={() => setClaims((prev) => prev.filter((_, i) => i !== idx))}
                  aria-label={t('common.delete')}
                  className="cursor-pointer rounded p-1.5 hover:bg-[var(--bg-hover)]"
                  style={{ color: 'var(--text-muted)' }}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          ))}
        </div>

        <TextInput
          label={t('woidc.fieldJwks')}
          type="url"
          value={jwksUrl}
          onChange={setJwksUrl}
          placeholder="https://token.actions.githubusercontent.com/.well-known/jwks"
        />

        <div
          className="space-y-2.5 rounded-lg border p-3"
          style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
        >
          <div className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
            {t('woidc.fieldScopes')}
          </div>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <AppSwitch
              checked={allowRead}
              onCheckedChange={setAllowRead}
              label={t('woidc.scopeRead')}
            />
            <AppSwitch
              checked={allowWrite}
              onCheckedChange={setAllowWrite}
              label={t('woidc.scopeWrite')}
            />
          </div>
        </div>

        <AppSwitch
          checked={enabled}
          onCheckedChange={setEnabled}
          label={t('woidc.fieldEnabled')}
        />

        {formError && (
          <div
            className="rounded-md border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--status-danger-bg)',
              borderColor: 'var(--status-danger-border)',
              color: 'var(--status-danger-text)',
            }}
          >
            {formError}
          </div>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <Button type="button" variant="secondary" onClick={() => onOpenChange(false)}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" variant="primary" disabled={saveMut.isPending}>
            {saveMut.isPending ? t('common.saving') : isEdit ? t('common.save') : t('common.create')}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
