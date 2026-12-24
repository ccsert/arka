import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Check,
  Clock,
  Globe,
  Info,
  Network,
  Route,
  ShieldAlert,
  ShieldCheck,
  WifiOff,
  X,
} from 'lucide-react';
import { listRoutingRules, updateRepository } from '../client/sdk.gen';
import type { Repository } from '../client/types.gen';
import { unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import {
  buildProxyGovernancePatch,
  COOLDOWN_HIGHLIGHT_FORMATS,
  extractProxyGovernanceFormValues,
  parseHostList,
  RELEASE_AGE_PRESETS,
  type OutboundProxyMode,
  type ProxyGovernanceFormValues,
} from '../lib/m2Payloads';
import { Button } from './ui/Button';
import { TextInput } from './ui/Input';
import { NumberInput } from './ui/NumberInput';
import { AppSelect } from './ui/Select';
import { StatusBadge } from './ui/StatusBadge';
import { AppSwitch } from './ui/Switch';
import { Textarea } from './ui/Textarea';
import { useToast } from './ui/Toast';

export function ProxyGovernanceSection({
  repo,
  canManageRouting,
  onSaved,
}: {
  onSaved?: () => void;
  repo: Repository;
  canManageRouting: boolean;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [values, setValues] = useState<ProxyGovernanceFormValues>(() =>
    extractProxyGovernanceFormValues(repo),
  );
  const [savedNotice, setSavedNotice] = useState(false);

  useEffect(() => {
    setValues(extractProxyGovernanceFormValues(repo));
  }, [repo]);

  const routingRulesQuery = useQuery({
    queryKey: ['routing-rules'],
    enabled: canManageRouting,
    retry: false,
    queryFn: async () => unwrap(await listRoutingRules()),
  });

  const patch = useMemo(() => buildProxyGovernancePatch(repo, values), [repo, values]);
  const isDirty = patch !== null;
  const isCooldownHighlight = COOLDOWN_HIGHLIGHT_FORMATS.has(repo.format);
  const redirectHostsCount = parseHostList(values.allowedRedirectHostsText).length;
  const routingDegraded = !canManageRouting || routingRulesQuery.isError;
  const routingRules = routingRulesQuery.data?.items ?? [];

  const saveMut = useMutation({
    mutationFn: async () => {
      if (!patch) return repo;
      return unwrap(await updateRepository({ path: { id: repo.id }, body: patch }));
    },
    onSuccess: () => {
      onSaved?.();
      setSavedNotice(true);
      setTimeout(() => setSavedNotice(false), 2600);
      toast.success(t('proxyPolicy.saved'));
      void qc.invalidateQueries({ queryKey: ['repository', repo.id] });
      void qc.invalidateQueries({ queryKey: ['repositories'] });
      void qc.invalidateQueries({ queryKey: ['platform', 'outbound-proxy'] });
      void qc.invalidateQueries({ queryKey: ['routing-rules'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!isDirty) return;
    setSavedNotice(false);
    saveMut.mutate();
  };

  return (
    <section
      className={onSaved ? 'space-y-4' : 'min-w-0 space-y-5 px-4 py-5 sm:px-6'}
      style={{ borderColor: 'var(--border-subtle)' }}
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          {!onSaved && <div
            className="flex items-center gap-1.5 text-[13px] font-semibold"
            style={{ color: 'var(--text-primary)' }}
          >
            <ShieldCheck className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
            {t('proxyPolicy.sectionTitle')}
          </div>}
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('proxyPolicy.sectionHint')}
          </p>
        </div>
        {repo.proxyPolicy?.outboundBlocked && (
          <StatusBadge tone="warning">
            {t('proxyPolicy.outboundBlockedBadge')}
          </StatusBadge>
        )}
      </div>

      <form onSubmit={handleSubmit} className="space-y-4">
        {/* 1. Routing Rule Binding */}
        <div
          className="space-y-2.5 rounded-lg border p-3.5"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <div className="flex items-center justify-between gap-2">
            <span
              className="flex items-center gap-1.5 text-xs font-medium"
              style={{ color: 'var(--text-primary)' }}
            >
              <Route className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
              {t('proxyPolicy.routingLabel')}
            </span>
            {values.routingRuleId && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={() => setValues((v) => ({ ...v, routingRuleId: '' }))}
              >
                <X className="h-3 w-3" />
                {t('proxyPolicy.routingUnbind')}
              </Button>
            )}
          </div>

          {routingDegraded ? (
            <div className="space-y-2">
              <div
                className="flex items-center justify-between gap-2 rounded-md border px-3 py-2 text-xs"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-subtle)',
                }}
              >
                <span style={{ color: 'var(--text-secondary)' }}>
                  {t('proxyPolicy.routingCurrentId')}:
                </span>
                {values.routingRuleId ? (
                  <code className="font-mono font-medium" style={{ color: 'var(--text-primary)' }}>
                    {values.routingRuleId}
                  </code>
                ) : (
                  <span style={{ color: 'var(--text-muted)' }}>{t('proxyPolicy.routingNone')}</span>
                )}
              </div>
              <p className="flex items-start gap-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                <Info className="mt-0.5 h-3 w-3 shrink-0" />
                <span>{t('proxyPolicy.routingDegradedHint')}</span>
              </p>
            </div>
          ) : (
            <AppSelect
              searchable
              value={values.routingRuleId || '__none__'}
              onValueChange={(val) =>
                setValues((v) => ({ ...v, routingRuleId: val === '__none__' ? '' : val }))
              }
              options={[
                { value: '__none__', label: t('proxyPolicy.routingNone') },
                ...routingRules.map((rule) => ({
                  value: rule.id,
                  label: rule.name,
                  description:
                    rule.mode === 'allow' ? t('routing.modeAllow') : t('routing.modeBlock'),
                })),
              ]}
            />
          )}
        </div>

        {/* 2. Cache-Only Outbound Block Switch */}
        <div
          className="rounded-lg border p-3.5"
          style={{
            backgroundColor: values.outboundBlocked
              ? 'var(--status-warning-bg)'
              : 'var(--bg-subtle)',
            borderColor: values.outboundBlocked
              ? 'var(--status-warning-border)'
              : 'var(--border-subtle)',
          }}
        >
          <div className="flex items-start gap-2.5">
            <WifiOff
              className="mt-0.5 h-4 w-4 shrink-0"
              style={{
                color: values.outboundBlocked
                  ? 'var(--status-warning-text)'
                  : 'var(--text-muted)',
              }}
            />
            <div className="min-w-0 flex-1">
              <AppSwitch
                checked={values.outboundBlocked}
                onCheckedChange={(checked) =>
                  setValues((v) => ({ ...v, outboundBlocked: checked }))
                }
                label={t('proxyPolicy.outboundBlockedLabel')}
                description={t('proxyPolicy.outboundBlockedDesc')}
              />
            </div>
          </div>
        </div>

        {/* 3. Outbound Proxy 3-State Mode */}
        <div className="space-y-2">
          <div className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
            <Network className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
            <span>{t('proxyPolicy.modeLabel')}</span>
          </div>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3" role="radiogroup">
            {(
              [
                {
                  value: 'inherit' as OutboundProxyMode,
                  title: t('proxyPolicy.modeInheritTitle'),
                  desc: t('proxyPolicy.modeInheritDesc'),
                },
                {
                  value: 'repo' as OutboundProxyMode,
                  title: t('proxyPolicy.modeRepoTitle'),
                  desc: t('proxyPolicy.modeRepoDesc'),
                },
                {
                  value: 'direct' as OutboundProxyMode,
                  title: t('proxyPolicy.modeDirectTitle'),
                  desc: t('proxyPolicy.modeDirectDesc'),
                },
              ] as const
            ).map((opt) => {
              const selected = values.outboundProxyMode === opt.value;
              return (
                <button
                  key={opt.value}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  onClick={() => setValues((v) => ({ ...v, outboundProxyMode: opt.value }))}
                  className="flex cursor-pointer flex-col items-start rounded-lg border px-3 py-2.5 text-left transition-colors"
                  style={{
                    borderColor: selected ? 'var(--accent)' : 'var(--border-subtle)',
                    backgroundColor: selected ? 'var(--accent-soft)' : 'var(--bg-surface)',
                  }}
                >
                  <span className="text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {opt.title}
                  </span>
                  <span className="mt-1 text-[11px] leading-snug" style={{ color: 'var(--text-muted)' }}>
                    {opt.desc}
                  </span>
                </button>
              );
            })}
          </div>
          {values.outboundProxyMode === '' && (
            <p className="flex items-start gap-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
              <Info className="mt-0.5 h-3 w-3 shrink-0" />
              <span>{t('proxyPolicy.modeLegacyHint')}</span>
            </p>
          )}
        </div>

        {/* 4. Minimum Release Age (Anti-Poisoning Cooldown) */}
        <div
          className="space-y-3 rounded-lg border p-3.5"
          style={{
            backgroundColor: isCooldownHighlight ? 'var(--accent-soft)' : 'var(--bg-subtle)',
            borderColor: isCooldownHighlight ? 'var(--accent-border)' : 'var(--border-subtle)',
          }}
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
              <Clock className="h-3.5 w-3.5" style={{ color: isCooldownHighlight ? 'var(--accent)' : 'var(--text-muted)' }} />
              <span>{t('proxyPolicy.cooldownTitle')}</span>
            </div>
            {isCooldownHighlight && (
              <StatusBadge tone="info" dot={false}>
                {t('proxyPolicy.cooldownBadge')}
              </StatusBadge>
            )}
          </div>

          <div className="flex flex-wrap gap-1.5">
            {RELEASE_AGE_PRESETS.map((preset) => {
              const active = values.minimumReleaseAgeMinutes === preset.minutes;
              const labelKey =
                preset.key === 'off'
                  ? 'proxyPolicy.cooldownOff'
                  : preset.key === '24h'
                    ? 'proxyPolicy.cooldown24h'
                    : preset.key === '48h'
                      ? 'proxyPolicy.cooldown48h'
                      : 'proxyPolicy.cooldown7d';
              return (
                <button
                  key={preset.key}
                  type="button"
                  onClick={() =>
                    setValues((v) => ({ ...v, minimumReleaseAgeMinutes: preset.minutes }))
                  }
                  className="cursor-pointer rounded-md border px-2.5 py-1 text-xs font-medium transition-colors"
                  style={{
                    borderColor: active ? 'var(--accent)' : 'var(--border-subtle)',
                    backgroundColor: active ? 'var(--bg-surface)' : 'var(--bg-surface)',
                    color: active ? 'var(--accent-text)' : 'var(--text-secondary)',
                    boxShadow: active ? '0 0 0 1px var(--accent)' : 'none',
                  }}
                >
                  {t(labelKey)}
                </button>
              );
            })}
          </div>

          <div className="max-w-xs">
            <NumberInput
              label={t('proxyPolicy.cooldownMinutesLabel')}
              value={values.minimumReleaseAgeMinutes}
              onChange={(val) => setValues((v) => ({ ...v, minimumReleaseAgeMinutes: val }))}
              min={0}
              max={5256000}
              step={60}
              unit="min"
            />
          </div>

          <p className="flex items-start gap-1.5 text-[11px] leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
            <ShieldAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" style={{ color: 'var(--accent-text)' }} />
            <span>
              {isCooldownHighlight
                ? t('proxyPolicy.cooldownHint')
                : t('proxyPolicy.cooldownUnsupportedHint')}
            </span>
          </p>
        </div>

        {/* 5. Allowed Cross-Origin Redirect Hosts */}
        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-2 text-xs">
            <span className="font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('proxyPolicy.redirectHostsLabel')}
            </span>
            <div className="flex items-center gap-2">
              <span className="tabular-nums font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('proxyPolicy.redirectHostsCount', { count: redirectHostsCount })}
              </span>
              {redirectHostsCount > 0 && (
                <button
                  type="button"
                  onClick={() => setValues((v) => ({ ...v, allowedRedirectHostsText: '' }))}
                  className="cursor-pointer text-[11px] font-medium hover:underline"
                  style={{ color: 'var(--status-danger-text)' }}
                >
                  {t('proxyPolicy.redirectHostsClear')}
                </button>
              )}
            </div>
          </div>
          <Textarea
            value={values.allowedRedirectHostsText}
            onChange={(val) => setValues((v) => ({ ...v, allowedRedirectHostsText: val }))}
            rows={3}
            mono
            placeholder={'files.pythonhosted.org\n*.githubusercontent.com'}
            hint={t('proxyPolicy.redirectHostsHint')}
          />
        </div>

        {/* 6. PyPI Custom Remote Index Path */}
        {repo.format === 'pypi' && (
          <TextInput
            label={t('proxyPolicy.remoteIndexPathLabel')}
            value={values.remoteIndexPath}
            onChange={(val) => setValues((v) => ({ ...v, remoteIndexPath: val }))}
            placeholder="whl/cu121 or /"
            hint={t('proxyPolicy.remoteIndexPathHint')}
            leftIcon={<Globe className="h-3.5 w-3.5" />}
          />
        )}

        {saveMut.isError && (
          <div
            className="rounded-md border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--status-danger-bg)',
              borderColor: 'var(--status-danger-border)',
              color: 'var(--status-danger-text)',
            }}
          >
            {saveMut.error.message}
          </div>
        )}

        <div className="flex items-center gap-3 pt-1">
          <Button type="submit" variant="primary" disabled={!isDirty || saveMut.isPending}>
            {saveMut.isPending ? t('common.saving') : t('common.save')}
          </Button>
          {!isDirty && !savedNotice && (
            <span className="text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('proxyPolicy.noChanges')}
            </span>
          )}
          {savedNotice && (
            <span
              className="inline-flex items-center gap-1 text-xs"
              style={{ color: 'var(--status-success-text)' }}
            >
              <Check className="h-3.5 w-3.5" />
              {t('proxyPolicy.saved')}
            </span>
          )}
        </div>
      </form>
    </section>
  );
}
