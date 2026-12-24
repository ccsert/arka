import { RepositoryProxyDirectory } from './RepositoryProxyDirectory';
import { useEffect, useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { AlertTriangle, Check, Globe, Lock } from 'lucide-react';
import { getOutboundProxy, updateOutboundProxy } from '../client/sdk.gen';
import { unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import {
  buildUpdateOutboundProxyBody,
  needsDisableOutboundProxyConfirm,
  parseHostList,
  validateSystemBypassHosts,
  willClearOutboundProxyPasswordOnIdentityChange,
} from '../lib/m2Payloads';
import { Button } from './ui/Button';
import { ConfirmDialog } from './ui/ConfirmDialog';
import { CredentialStatusBadge } from './ui/CredentialStatusBadge';
import { ErrorState } from './ui/ErrorState';
import { TextInput } from './ui/Input';
import { StatusBadge } from './ui/StatusBadge';
import { AppSwitch } from './ui/Switch';
import { Textarea } from './ui/Textarea';
import { useToast } from './ui/Toast';

export function OutboundProxyTab() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [url, setUrl] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [clearPassword, setClearPassword] = useState(false);
  const [bypassHostsText, setBypassHostsText] = useState('');
  const [formError, setFormError] = useState('');
  const [savedNotice, setSavedNotice] = useState(false);
  const [confirmDisableOpen, setConfirmDisableOpen] = useState(false);

  const proxyQuery = useQuery({
    queryKey: ['platform', 'outbound-proxy'],
    queryFn: async () => unwrap(await getOutboundProxy()),
  });

  useEffect(() => {
    const data = proxyQuery.data;
    if (!data) return;
    setUrl(data.url ?? '');
    setUsername(data.username ?? '');
    setPassword('');
    setClearPassword(false);
    setBypassHostsText((data.bypassHosts ?? []).join('\n'));
    setFormError('');
  }, [proxyQuery.data]);

  const saveMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await updateOutboundProxy({
          body: buildUpdateOutboundProxyBody({
            url,
            username,
            password,
            clearPassword,
            bypassHostsText,
          }),
        }),
      ),
    onSuccess: () => {
      setConfirmDisableOpen(false);
      setPassword('');
      setClearPassword(false);
      setSavedNotice(true);
      setTimeout(() => setSavedNotice(false), 2600);
      toast.success(t('outboundProxy.saved'));
      void qc.invalidateQueries({ queryKey: ['platform', 'outbound-proxy'] });
    },
    onError: (err) => {
      setConfirmDisableOpen(false);
      toast.apiError(err);
    },
  });

  if (proxyQuery.isError) {
    return (
      <div className="px-4 py-5 md:px-6">
        <ErrorState error={proxyQuery.error} onRetry={() => void proxyQuery.refetch()} />
      </div>
    );
  }

  const current = proxyQuery.data;
  const isConfigured = Boolean(current?.url?.trim());
  const willDropPassword = willClearOutboundProxyPasswordOnIdentityChange(current, {
    url,
    username,
    password,
    clearPassword,
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setFormError('');
    setSavedNotice(false);

    const bypassHosts = parseHostList(bypassHostsText);
    const bypassErr = validateSystemBypassHosts(bypassHosts);
    if (bypassErr === 'wildcard_forbidden') {
      setFormError(t('outboundProxy.bypassWildcardErr'));
      return;
    }
    if (bypassErr === 'too_many') {
      setFormError(t('outboundProxy.bypassTooManyErr'));
      return;
    }

    if (needsDisableOutboundProxyConfirm(current, url)) {
      setConfirmDisableOpen(true);
      return;
    }

    saveMut.mutate();
  };

  const changed = url.trim() !== (current?.url ?? '') || username.trim() !== (current?.username ?? '')
    || password.length > 0 || clearPassword || bypassHostsText !== (current?.bypassHosts ?? []).join('\n');
  return (
    <div className="grid max-w-[82rem] items-start gap-6 px-4 py-5 md:px-6 xl:grid-cols-[minmax(0,1.65fr)_minmax(20rem,1fr)]">
      <div className="min-w-0 max-w-4xl space-y-4">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--text-secondary)]">
          <StatusBadge tone={isConfigured ? 'success' : 'neutral'}>
            {isConfigured ? t('outboundProxy.statusActive') : t('outboundProxy.statusDisabled')}
          </StatusBadge>
          <span>{t('outboundProxy.inheritCount', { count: current?.repositoryCount ?? 0 })}</span>
          <p className="w-full leading-5">{t('outboundProxy.subtitle')}</p>
        </div>
        <form onSubmit={handleSubmit} className="space-y-4">
          <TextInput
            label={t('outboundProxy.fieldUrl')}
            value={url}
            onChange={(val) => {
              setUrl(val);
              setFormError('');
            }}
            placeholder="http://proxy.corp:8080"
            hint={t('outboundProxy.fieldUrlHint')}
            leftIcon={<Globe className="h-3.5 w-3.5" />}
          />

          <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
            <TextInput
              label={t('outboundProxy.fieldUsername')}
              value={username}
              onChange={setUsername}
              disabled={!url.trim()}
              placeholder="proxy-svc"
            />
            <TextInput
              label={t('outboundProxy.fieldPassword')}
              labelExtra={
                <CredentialStatusBadge
                  configured={Boolean(current?.hasPassword)}
                  size="xs"
                />
              }
              type="password"
              value={password}
              onChange={setPassword}
              disabled={!url.trim() || clearPassword}
              placeholder={current?.hasPassword ? '••••••••' : 'secret'}
              hint={
                current?.hasPassword && !willDropPassword
                  ? t('outboundProxy.fieldPasswordKeepHint')
                  : undefined
              }
              leftIcon={<Lock className="h-3.5 w-3.5" />}
            />
          </div>

          {current?.hasPassword && url.trim() !== '' && (
            <AppSwitch
              checked={clearPassword}
              onCheckedChange={(checked) => {
                setClearPassword(checked);
                if (checked) setPassword('');
              }}
              label={t('outboundProxy.clearPasswordLabel')}
              description={t('outboundProxy.clearPasswordHint')}
            />
          )}

          {willDropPassword && url.trim() !== '' && (
            <div
              role="status"
              className="flex items-start gap-2 rounded-md border px-3 py-2.5 text-xs"
              style={{
                backgroundColor: 'var(--status-warning-bg)',
                borderColor: 'var(--status-warning-border)',
                color: 'var(--status-warning-text)',
              }}
            >
              <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <div className="space-y-0.5">
                <div className="font-semibold">{t('outboundProxy.identityChangeWarnTitle')}</div>
                <p className="text-[11px] opacity-90">{t('outboundProxy.identityChangeWarnBody')}</p>
              </div>
            </div>
          )}

          <Textarea
            label={t('outboundProxy.fieldBypass')}
            value={bypassHostsText}
            onChange={(val) => {
              setBypassHostsText(val);
              setFormError('');
            }}
            rows={4}
            mono
            placeholder={'localhost\n127.0.0.1\n*.internal.corp'}
            hint={t('outboundProxy.fieldBypassHint')}
          />

          {(formError || saveMut.isError) && (
            <div
              className="rounded-md border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--status-danger-bg)',
                borderColor: 'var(--status-danger-border)',
                color: 'var(--status-danger-text)',
              }}
            >
              {formError || saveMut.error?.message}
            </div>
          )}

          <div className="flex items-center gap-3 pt-1">
            <Button type="submit" variant="primary" disabled={!changed || saveMut.isPending || proxyQuery.isLoading}>
              {saveMut.isPending ? t('common.saving') : t('common.save')}
            </Button>
            {savedNotice && !changed && (
              <span
                className="inline-flex items-center gap-1 text-xs"
                style={{ color: 'var(--status-success-text)' }}
              >
                <Check className="h-3.5 w-3.5" />
                {t('outboundProxy.saved')}
              </span>
            )}
          </div>
        </form>
      </div>
      <RepositoryProxyDirectory />
      <ConfirmDialog
        open={confirmDisableOpen}
        onOpenChange={setConfirmDisableOpen}
        title={t('confirm.disableOutboundProxyTitle')}
        description={t('confirm.disableOutboundProxyDesc', {
          count: current?.repositoryCount ?? 0,
        })}
        impact={t('confirm.disableOutboundProxyImpact')}
        confirmLabel={t('confirm.disableOutboundProxyBtn')}
        variant="warning"
        loading={saveMut.isPending}
        onConfirm={() => saveMut.mutate()}
      />
    </div>
  );
}
