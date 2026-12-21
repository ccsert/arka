import { useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { AlertTriangle, Building2, KeyRound, Lock, Pencil, Plug, Plus, Trash2 } from 'lucide-react';
import {
  deleteLdapProvider,
  deleteOidcProvider,
  listLdapProviders,
  listOidcProviders,
  testLdapProvider,
  upsertLdapProvider,
  upsertOidcProvider,
} from '../client/sdk.gen';
import type { LdapProvider, OidcProvider } from '../client/types.gen';
import { Button } from './ui/Button';
import { ConfirmDialog } from './ui/ConfirmDialog';
import { CopyButton } from './ui/CopyButton';
import { CredentialStatusBadge } from './ui/CredentialStatusBadge';
import { EmptyState } from './ui/EmptyState';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';
import { SectionToolbar } from './ui/SectionToolbar';
import { AppSelect } from './ui/Select';
import { StatusBadge } from './ui/StatusBadge';
import { AppSwitch } from './ui/Switch';
import { useToast } from './ui/Toast';
import { unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import {
  buildUpsertOidcBody,
  findExistingOidcWithSecret,
  willClearOidcSecretOnSave,
} from '../lib/m1Payloads';

function parseCommaList(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

export function SsoLdapTab() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [oidcDialogOpen, setOidcDialogOpen] = useState(false);
  const [ldapDialogOpen, setLdapDialogOpen] = useState(false);
  const [pendingDeleteOidc, setPendingDeleteOidc] = useState<{ id: string; name: string } | null>(null);
  const [pendingDeleteLdap, setPendingDeleteLdap] = useState<{ id: string; name: string } | null>(null);

  // OIDC form
  const [editingOidc, setEditingOidc] = useState<OidcProvider | null>(null);
  const [oidcName, setOidcName] = useState('');
  const [oidcIssuer, setOidcIssuer] = useState('');
  const [oidcClientId, setOidcClientId] = useState('');
  const [oidcClientSecret, setOidcClientSecret] = useState('');
  const [oidcRedirect, setOidcRedirect] = useState(`${window.location.origin}/auth/oidc/callback`);
  const [oidcDefaultRole, setOidcDefaultRole] = useState<'member' | 'admin'>('member');
  const [oidcEnabled, setOidcEnabled] = useState(true);
  const [confirmClearOidcSecretOpen, setConfirmClearOidcSecretOpen] = useState(false);

  // LDAP form
  const [editingLdapId, setEditingLdapId] = useState('');
  const [editingLdapHasBindPassword, setEditingLdapHasBindPassword] = useState(false);
  const [ldapName, setLdapName] = useState('');
  const [ldapUrl, setLdapUrl] = useState('');
  const [ldapUserBaseDn, setLdapUserBaseDn] = useState('');
  const [ldapBindDn, setLdapBindDn] = useState('');
  const [ldapBindPassword, setLdapBindPassword] = useState('');
  const [ldapUserFilter, setLdapUserFilter] = useState('(|(uid=%s)(sAMAccountName=%s)(mail=%s))');
  const [ldapUsernameAttr, setLdapUsernameAttr] = useState('uid');
  const [ldapDisplayNameAttr, setLdapDisplayNameAttr] = useState('cn');
  const [ldapEmailAttr, setLdapEmailAttr] = useState('mail');
  const [ldapGroupBaseDn, setLdapGroupBaseDn] = useState('');
  const [ldapGroupFilter, setLdapGroupFilter] = useState('(|(member=%s)(uniqueMember=%s)(memberUid=%s))');
  const [ldapGroupNameAttr, setLdapGroupNameAttr] = useState('cn');
  const [ldapAdminGroups, setLdapAdminGroups] = useState('');
  const [ldapDefaultRole, setLdapDefaultRole] = useState<'member' | 'admin'>('member');
  const [ldapStartTls, setLdapStartTls] = useState(false);
  const [ldapInsecureTls, setLdapInsecureTls] = useState(false);
  const [ldapEnabled, setLdapEnabled] = useState(true);
  const [showLdapAdvanced, setShowLdapAdvanced] = useState(false);
  const [ldapTestResults, setLdapTestResults] = useState<
    Record<string, { ok: boolean; latencyMs?: number; error?: string }>
  >({});
  const [testingLdapId, setTestingLdapId] = useState('');

  const oidcQuery = useQuery({
    queryKey: ['oidc', 'providers'],
    queryFn: async () => unwrap(await listOidcProviders()),
  });

  const ldapQuery = useQuery({
    queryKey: ['ldap', 'providers'],
    queryFn: async () => unwrap(await listLdapProviders()),
  });

  const resetOidcForm = () => {
    setEditingOidc(null);
    setOidcName('');
    setOidcIssuer('');
    setOidcClientId('');
    setOidcClientSecret('');
    setOidcRedirect(`${window.location.origin}/auth/oidc/callback`);
    setOidcDefaultRole('member');
    setOidcEnabled(true);
    setConfirmClearOidcSecretOpen(false);
  };

  const openEditOidc = (p: OidcProvider) => {
    setEditingOidc(p);
    setOidcName(p.name);
    setOidcIssuer(p.issuerUrl);
    setOidcClientId(p.clientId);
    setOidcClientSecret('');
    setOidcRedirect(p.redirectUrl);
    setOidcDefaultRole(p.defaultRole);
    setOidcEnabled(p.enabled);
    setOidcDialogOpen(true);
  };

  const upsertOidcMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await upsertOidcProvider({
          body: buildUpsertOidcBody({
            name: oidcName,
            issuerUrl: oidcIssuer,
            clientId: oidcClientId,
            clientSecret: oidcClientSecret,
            redirectUrl: oidcRedirect,
            defaultRole: oidcDefaultRole,
            enabled: oidcEnabled,
            adminGroups: editingOidc?.adminGroups ?? undefined,
            scopes: editingOidc?.scopes ?? undefined,
          }),
        }),
      ),
    onSuccess: () => {
      resetOidcForm();
      setOidcDialogOpen(false);
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['oidc', 'providers'] });
    },
    onError: (err) => {
      setConfirmClearOidcSecretOpen(false);
      toast.apiError(err);
    },
  });

  const deleteOidcMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteOidcProvider({ path: { id } })),
    onSuccess: () => {
      setPendingDeleteOidc(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['oidc', 'providers'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const resetLdapForm = () => {
    setEditingLdapId('');
    setEditingLdapHasBindPassword(false);
    setLdapName('');
    setLdapUrl('');
    setLdapUserBaseDn('');
    setLdapBindDn('');
    setLdapBindPassword('');
    setLdapUserFilter('(|(uid=%s)(sAMAccountName=%s)(mail=%s))');
    setLdapUsernameAttr('uid');
    setLdapDisplayNameAttr('cn');
    setLdapEmailAttr('mail');
    setLdapGroupBaseDn('');
    setLdapGroupFilter('(|(member=%s)(uniqueMember=%s)(memberUid=%s))');
    setLdapGroupNameAttr('cn');
    setLdapAdminGroups('');
    setLdapDefaultRole('member');
    setLdapStartTls(false);
    setLdapInsecureTls(false);
    setLdapEnabled(true);
    setShowLdapAdvanced(false);
  };

  const openEditLdap = (p: LdapProvider) => {
    setEditingLdapId(p.id);
    setEditingLdapHasBindPassword(p.hasBindPassword);
    setLdapName(p.name);
    setLdapUrl(p.url);
    setLdapUserBaseDn(p.userBaseDn);
    setLdapBindDn(p.bindDn ?? '');
    setLdapBindPassword('');
    setLdapUserFilter(p.userFilter);
    setLdapUsernameAttr(p.usernameAttr);
    setLdapDisplayNameAttr(p.displayNameAttr);
    setLdapEmailAttr(p.emailAttr);
    setLdapGroupBaseDn(p.groupBaseDn ?? '');
    setLdapGroupFilter(p.groupFilter ?? '(|(member=%s)(uniqueMember=%s)(memberUid=%s))');
    setLdapGroupNameAttr(p.groupNameAttr ?? 'cn');
    setLdapAdminGroups((p.adminGroups ?? []).join(', '));
    setLdapDefaultRole(p.defaultRole);
    setLdapStartTls(p.startTls);
    setLdapInsecureTls(p.insecureSkipVerify);
    setLdapEnabled(p.enabled);
    setLdapDialogOpen(true);
  };

  const upsertLdapMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await upsertLdapProvider({
          body: {
            name: ldapName.trim(),
            url: ldapUrl.trim(),
            startTls: ldapStartTls,
            insecureSkipVerify: ldapInsecureTls,
            bindDn: ldapBindDn.trim() || undefined,
            bindPassword: ldapBindPassword || undefined,
            userBaseDn: ldapUserBaseDn.trim(),
            userFilter: ldapUserFilter.trim() || undefined,
            usernameAttr: ldapUsernameAttr.trim() || undefined,
            displayNameAttr: ldapDisplayNameAttr.trim() || undefined,
            emailAttr: ldapEmailAttr.trim() || undefined,
            groupBaseDn: ldapGroupBaseDn.trim() || undefined,
            groupFilter: ldapGroupFilter.trim() || undefined,
            groupNameAttr: ldapGroupNameAttr.trim() || undefined,
            defaultRole: ldapDefaultRole,
            adminGroups: parseCommaList(ldapAdminGroups),
            enabled: ldapEnabled,
          },
        }),
      ),
    onSuccess: () => {
      resetLdapForm();
      setLdapDialogOpen(false);
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['ldap', 'providers'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteLdapMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteLdapProvider({ path: { id } })),
    onSuccess: () => {
      setPendingDeleteLdap(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['ldap', 'providers'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const testLdapMut = useMutation({
    mutationFn: async (id: string) => {
      setTestingLdapId(id);
      return unwrap(await testLdapProvider({ path: { id } }));
    },
    onSuccess: (res, id) => {
      setLdapTestResults((prev) => ({
        ...prev,
        [id]: { ok: res.success, latencyMs: res.latencyMs },
      }));
      toast.success(t('platform.ldapTestOk', { ms: res.latencyMs }));
    },
    onError: (err, id) => {
      setLdapTestResults((prev) => ({
        ...prev,
        [id]: { ok: false, error: err.message },
      }));
      toast.apiError(err);
    },
    onSettled: () => setTestingLdapId(''),
  });

  const oidcList = oidcQuery.data?.items ?? [];
  const ldapList = ldapQuery.data?.items ?? [];
  const oidcTargetWithSecret = findExistingOidcWithSecret(editingOidc, oidcName, oidcList);

  return (
    <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
      {/* OIDC section */}
      <section style={{ borderColor: 'var(--border-subtle)' }}>
        <SectionToolbar
          icon={<KeyRound className="h-3.5 w-3.5" />}
          title={t('platform.oidcTitle')}
          count={oidcList.length}
          actions={
            oidcList.length > 0 ? (
              <Button
                size="sm"
                variant="primary"
                onClick={() => {
                  resetOidcForm();
                  setOidcDialogOpen(true);
                }}
              >
                <Plus className="h-3.5 w-3.5" />
                {t('platform.oidcAdd')}
              </Button>
            ) : undefined
          }
        />

        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {oidcList.length === 0 ? (
            <EmptyState
              compact
              icon={<KeyRound className="h-4 w-4" />}
              title={t('platform.oidcEmpty')}
              action={
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => {
                    resetOidcForm();
                    setOidcDialogOpen(true);
                  }}
                >
                  <Plus className="h-3.5 w-3.5" />
                  {t('platform.oidcAdd')}
                </Button>
              }
            />
          ) : (
            oidcList.map((p) => (
              <div
                key={p.id}
                className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3.5 text-[13px]"
                style={{ borderColor: 'var(--border-subtle)' }}
              >
                <div className="min-w-0 space-y-0.5">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {p.name}
                    </span>
                    <StatusBadge tone={p.enabled ? 'success' : 'neutral'} dot={false}>
                      {p.enabled ? t('common.enabled') : t('common.disabled')}
                    </StatusBadge>
                    <CredentialStatusBadge
                      configured={p.hasClientSecret}
                      label={t('cred.clientSecretEncrypted')}
                      unconfiguredLabel={t('cred.unconfigured')}
                      size="xs"
                    />
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    <span className="truncate">{p.issuerUrl}</span>
                    <CopyButton value={p.redirectUrl} label={t('platform.oidcCopyCallback')} />
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  <Button size="sm" variant="secondary" onClick={() => openEditOidc(p)}>
                    <Pencil className="h-3 w-3" />
                    {t('platform.oidcEdit')}
                  </Button>
                  <button
                    type="button"
                    onClick={() => setPendingDeleteOidc({ id: p.id, name: p.name })}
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
      </section>

      {/* LDAP section */}
      <section style={{ borderColor: 'var(--border-subtle)' }}>
        <SectionToolbar
          icon={<Building2 className="h-3.5 w-3.5" />}
          title={t('platform.ldapTitle')}
          count={ldapList.length}
          actions={
            ldapList.length > 0 ? (
              <Button
                size="sm"
                variant="secondary"
                onClick={() => {
                  resetLdapForm();
                  setLdapDialogOpen(true);
                }}
              >
                <Plus className="h-3.5 w-3.5" />
                {t('platform.ldapSave')}
              </Button>
            ) : undefined
          }
        />

        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {ldapList.length === 0 ? (
            <EmptyState
              compact
              icon={<Building2 className="h-4 w-4" />}
              title={t('platform.ldapEmpty')}
              action={
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => {
                    resetLdapForm();
                    setLdapDialogOpen(true);
                  }}
                >
                  <Plus className="h-3.5 w-3.5" />
                  {t('platform.ldapSave')}
                </Button>
              }
            />
          ) : (
            ldapList.map((p) => {
              const tr = ldapTestResults[p.id];
              return (
                <div
                  key={p.id}
                  className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3.5 text-[13px]"
                  style={{ borderColor: 'var(--border-subtle)' }}
                >
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {p.name}
                      </span>
                      <StatusBadge tone={p.enabled ? 'success' : 'neutral'} dot={false}>
                        {p.enabled ? t('common.enabled') : t('common.disabled')}
                      </StatusBadge>
                      <CredentialStatusBadge
                        configured={p.hasBindPassword}
                        label={t('cred.bindPasswordEncrypted')}
                        unconfiguredLabel={t('cred.unconfigured')}
                        size="xs"
                      />
                      {tr && (
                        <span
                          style={{
                            color: tr.ok ? 'var(--status-success-text)' : 'var(--status-danger-text)',
                          }}
                        >
                          {tr.ok
                            ? t('platform.ldapTestOk', { ms: tr.latencyMs ?? 0 })
                            : t('platform.ldapTestFail', { msg: tr.error ?? 'error' })}
                        </span>
                      )}
                    </div>
                    <div className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {p.url} · {p.userBaseDn}
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={testingLdapId === p.id}
                      onClick={() => testLdapMut.mutate(p.id)}
                    >
                      <Plug className="h-3 w-3" />
                      {testingLdapId === p.id ? t('platform.ldapTesting') : t('platform.ldapTestBtn')}
                    </Button>
                    <Button size="sm" variant="secondary" onClick={() => openEditLdap(p)}>
                      <Pencil className="h-3 w-3" />
                      {t('platform.ldapEdit')}
                    </Button>
                    <button
                      type="button"
                      onClick={() => setPendingDeleteLdap({ id: p.id, name: p.name })}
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
      </section>

      {/* OIDC Modal */}
      <Modal
        open={oidcDialogOpen}
        onOpenChange={(open) => {
          setOidcDialogOpen(open);
          if (!open) resetOidcForm();
        }}
        title={editingOidc ? t('platform.oidcEditTitle') : t('platform.oidcTitle')}
        size="lg"
      >
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            if (willClearOidcSecretOnSave(editingOidc, oidcName, oidcList, oidcClientSecret)) {
              setConfirmClearOidcSecretOpen(true);
              return;
            }
            upsertOidcMut.mutate();
          }}
          className="space-y-3.5"
        >
          <TextInput
            label={t('platform.oidcName')}
            value={oidcName}
            onChange={setOidcName}
            required
            disabled={Boolean(editingOidc)}
            placeholder="corp-okta"
          />
          <TextInput label={t('platform.oidcIssuer')} type="url" value={oidcIssuer} onChange={setOidcIssuer} required placeholder="https://idp.example.com" />
          <TextInput label={t('platform.oidcClientId')} value={oidcClientId} onChange={setOidcClientId} required placeholder="arka-console" />

          <div className="space-y-2">
            <TextInput
              label={t('platform.oidcClientSecret')}
              labelExtra={
                oidcTargetWithSecret ? (
                  <CredentialStatusBadge configured label={t('cred.encryptedSaved')} size="xs" />
                ) : editingOidc ? (
                  <CredentialStatusBadge configured={false} size="xs" />
                ) : undefined
              }
              type="password"
              value={oidcClientSecret}
              onChange={setOidcClientSecret}
              placeholder={t('platform.oidcClientSecretPlaceholder')}
              leftIcon={<Lock className="h-3.5 w-3.5" />}
            />
            {oidcTargetWithSecret && (
              <div
                role="alert"
                className="flex items-start gap-2.5 rounded-lg border px-3 py-2.5 text-xs"
                style={{
                  backgroundColor: 'var(--status-warning-bg)',
                  borderColor: 'var(--status-warning-border)',
                  color: 'var(--status-warning-text)',
                }}
              >
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
                <div className="space-y-0.5">
                  <div className="font-semibold">{t('platform.oidcSecretClearWarningTitle')}</div>
                  <p className="text-[11px] leading-relaxed">
                    {t('platform.oidcSecretClearWarningBody')}
                  </p>
                </div>
              </div>
            )}
          </div>

          <TextInput label={t('platform.oidcRedirect')} type="url" value={oidcRedirect} onChange={setOidcRedirect} required />
          <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
            <AppSelect
              label={t('platform.ldapDefaultRole')}
              value={oidcDefaultRole}
              onValueChange={(v) => {
                if (v === 'member' || v === 'admin') setOidcDefaultRole(v);
              }}
              options={[
                { value: 'member', label: t('access.roleMember') },
                { value: 'admin', label: t('access.roleAdmin') },
              ]}
            />
            <div className="pb-1.5">
              <AppSwitch
                checked={oidcEnabled}
                onCheckedChange={setOidcEnabled}
                label={t('platform.oidcEnabled')}
              />
            </div>
          </div>
          {upsertOidcMut.isError && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {upsertOidcMut.error.message}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setOidcDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={upsertOidcMut.isPending}>
              {upsertOidcMut.isPending ? t('common.saving') : t('platform.oidcSave')}
            </Button>
          </div>
        </form>
      </Modal>

      {/* LDAP Modal */}
      <Modal
        open={ldapDialogOpen}
        onOpenChange={(open) => {
          setLdapDialogOpen(open);
          if (!open) resetLdapForm();
        }}
        title={editingLdapId ? t('platform.ldapUpdate') : t('platform.ldapSave')}
        size="lg"
      >
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            upsertLdapMut.mutate();
          }}
          className="space-y-3"
        >
          <div className="grid grid-cols-2 gap-2.5">
            <TextInput label={t('platform.ldapName')} value={ldapName} onChange={setLdapName} required placeholder="corp-ad" />
            <TextInput label={t('platform.ldapUrl')} value={ldapUrl} onChange={setLdapUrl} required placeholder="ldaps://ldap.corp:636" />
          </div>
          <TextInput label={t('platform.ldapUserBaseDn')} value={ldapUserBaseDn} onChange={setLdapUserBaseDn} required placeholder="ou=users,dc=corp,dc=local" />
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <TextInput label={t('platform.ldapBindDn')} value={ldapBindDn} onChange={setLdapBindDn} placeholder="cn=svc,dc=corp,dc=local" />
            <TextInput
              label={t('platform.ldapBindPassword')}
              labelExtra={
                editingLdapId ? (
                  <CredentialStatusBadge configured={editingLdapHasBindPassword} size="xs" />
                ) : undefined
              }
              type="password"
              value={ldapBindPassword}
              onChange={setLdapBindPassword}
              placeholder="••••••••"
              hint={
                editingLdapId && editingLdapHasBindPassword
                  ? t('platform.ldapPasswordEncryptedHint')
                  : undefined
              }
              leftIcon={<Lock className="h-3.5 w-3.5" />}
            />
          </div>
          <AppSelect
            label={t('platform.ldapDefaultRole')}
            value={ldapDefaultRole}
            onValueChange={(v) => {
              if (v === 'member' || v === 'admin') setLdapDefaultRole(v);
            }}
            options={[
              { value: 'member', label: t('access.roleMember') },
              { value: 'admin', label: t('access.roleAdmin') },
            ]}
          />
          <TextInput label={t('platform.ldapAdminGroups')} value={ldapAdminGroups} onChange={setLdapAdminGroups} placeholder="cn=admins,ou=groups,dc=corp,dc=local" />
          <div className="flex flex-wrap gap-4 pt-1">
            <AppSwitch checked={ldapStartTls} onCheckedChange={setLdapStartTls} label={t('platform.ldapStartTls')} />
            <AppSwitch checked={ldapInsecureTls} onCheckedChange={setLdapInsecureTls} label={t('platform.ldapInsecureTls')} />
            <AppSwitch checked={ldapEnabled} onCheckedChange={setLdapEnabled} label={t('platform.ldapEnabled')} />
          </div>
          <button
            type="button"
            onClick={() => setShowLdapAdvanced((v) => !v)}
            className="cursor-pointer text-xs hover:underline"
            style={{ color: 'var(--accent-text)' }}
          >
            {showLdapAdvanced ? t('platform.ldapAdvancedHide') : t('platform.ldapAdvancedShow')}
          </button>
          {showLdapAdvanced && (
            <div
              className="space-y-2.5 rounded-md border p-3"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
            >
              <TextInput label={t('platform.ldapUserFilter')} value={ldapUserFilter} onChange={setLdapUserFilter} />
              <div className="grid grid-cols-3 gap-2">
                <TextInput label={t('platform.ldapUsernameAttr')} value={ldapUsernameAttr} onChange={setLdapUsernameAttr} />
                <TextInput label={t('platform.ldapDisplayNameAttr')} value={ldapDisplayNameAttr} onChange={setLdapDisplayNameAttr} />
                <TextInput label={t('platform.ldapEmailAttr')} value={ldapEmailAttr} onChange={setLdapEmailAttr} />
              </div>
              <TextInput label={t('platform.ldapGroupBaseDn')} value={ldapGroupBaseDn} onChange={setLdapGroupBaseDn} />
              <div className="grid grid-cols-2 gap-2">
                <TextInput label={t('platform.ldapGroupFilter')} value={ldapGroupFilter} onChange={setLdapGroupFilter} />
                <TextInput label={t('platform.ldapGroupNameAttr')} value={ldapGroupNameAttr} onChange={setLdapGroupNameAttr} />
              </div>
            </div>
          )}
          {upsertLdapMut.isError && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {upsertLdapMut.error.message}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setLdapDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={upsertLdapMut.isPending}>
              {editingLdapId ? t('platform.ldapUpdate') : t('platform.ldapSave')}
            </Button>
          </div>
        </form>
      </Modal>

      <ConfirmDialog
        open={confirmClearOidcSecretOpen}
        onOpenChange={setConfirmClearOidcSecretOpen}
        title={t('confirm.clearOidcSecretTitle')}
        description={t('confirm.clearOidcSecretDesc')}
        impact={t('confirm.clearOidcSecretImpact')}
        targetName={oidcTargetWithSecret?.name ?? oidcName}
        confirmLabel={t('confirm.clearOidcSecretBtn')}
        variant="warning"
        loading={upsertOidcMut.isPending}
        onConfirm={() => upsertOidcMut.mutate()}
      />

      <ConfirmDialog
        open={Boolean(pendingDeleteOidc)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteOidc(null);
        }}
        title={t('confirm.deleteOidcTitle')}
        description={t('confirm.deleteOidcDesc')}
        targetName={pendingDeleteOidc?.name}
        confirmLabel={t('common.delete')}
        loading={deleteOidcMut.isPending}
        onConfirm={() => {
          if (pendingDeleteOidc) deleteOidcMut.mutate(pendingDeleteOidc.id);
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingDeleteLdap)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteLdap(null);
        }}
        title={t('confirm.deleteLdapTitle')}
        description={t('confirm.deleteLdapDesc')}
        targetName={pendingDeleteLdap?.name}
        confirmLabel={t('common.delete')}
        loading={deleteLdapMut.isPending}
        onConfirm={() => {
          if (pendingDeleteLdap) deleteLdapMut.mutate(pendingDeleteLdap.id);
        }}
      />
    </div>
  );
}
