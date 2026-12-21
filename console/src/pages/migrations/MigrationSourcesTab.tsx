import { useState } from 'react';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Activity, ArrowLeftRight, PlugZap, Plus, Trash2, X } from 'lucide-react';
import {
  deleteMigrationSource,
  preflightMigrationSource,
  testMigrationSource,
} from '../../client/sdk.gen';
import type { MigrationPreflightResponse, MigrationSource } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { CopyButton } from '../../components/ui/CopyButton';
import { CredentialStatusBadge } from '../../components/ui/CredentialStatusBadge';
import { EmptyState } from '../../components/ui/EmptyState';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { useToast } from '../../components/ui/Toast';
import { unwrap, unwrapVoid } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import type { ReactNode } from 'react';

export function useMigrationSources() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [pendingDeleteSource, setPendingDeleteSource] = useState<{ id: string; name: string } | null>(null);
  const [selectedSourceId, setSelectedSourceId] = useState('');
  const [testResults, setTestResults] = useState<Record<string, { ok: boolean; message: string }>>({});
  const [testingId, setTestingId] = useState('');
  const [preflightSourceName, setPreflightSourceName] = useState('');
  const [preflightReport, setPreflightReport] = useState<MigrationPreflightResponse | null>(null);
  const testSrcMut = useMutation({
    mutationFn: async (id: string) => {
      setTestingId(id);
      return unwrap(await testMigrationSource({ path: { id } }));
    },
    onSuccess: (res, id) => {
      setTestResults((prev) => ({
        ...prev,
        [id]: { ok: res.ok, message: res.message || 'OK' },
      }));
      if (res.ok) {
        toast.success(res.message || 'OK');
      } else {
        toast.error(res.message || t('toast.errorTitle'));
      }
    },
    onError: (err, id) => {
      setTestResults((prev) => ({
        ...prev,
        [id]: { ok: false, message: err.message },
      }));
      toast.apiError(err);
    },
    onSettled: () => setTestingId(''),
  });

  const preflightMut = useMutation({
    mutationFn: async (args: { id: string; name: string }) => {
      setPreflightSourceName(args.name);
      return unwrap(await preflightMigrationSource({ path: { id: args.id } }));
    },
    onSuccess: (report) => {
      setPreflightReport(report);
      toast.info(t('mig.preflightTitle'));
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteSrcMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteMigrationSource({ path: { id } })),
    onSuccess: (_, id) => {
      setPendingDeleteSource(null);
      if (selectedSourceId === id) setSelectedSourceId('');
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['migrations', 'sources'] });
    },
    onError: (err) => toast.apiError(err),
  });

  return {
    selectedSourceId, setSelectedSourceId, testResults, testingId,
    preflightSourceName, preflightReport, setPreflightReport, pendingDeleteSource, setPendingDeleteSource,
    testSrcMut, preflightMut, deleteSrcMut,
  };
}

export function MigrationSourcesTab({ sources, model, onAddSource, children }: {
  sources: MigrationSource[];
  model: ReturnType<typeof useMigrationSources>;
  onAddSource: () => void;
  children: ReactNode;
}) {
  const { t } = useI18n();
  const {
    selectedSourceId, setSelectedSourceId, testResults, testingId,
    preflightSourceName, preflightReport, setPreflightReport, pendingDeleteSource, setPendingDeleteSource,
    testSrcMut, preflightMut, deleteSrcMut,
  } = model;
  return (
    <>
      <Tabs.Content value="sources" className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
        <section style={{ borderColor: 'var(--border-subtle)' }}>
          <div
            className="border-b px-6 py-2 text-xs font-medium"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            {t('mig.sourcesTitle')} ({sources.length})
          </div>
          {sources.length === 0 ? (
            <EmptyState
              icon={<ArrowLeftRight className="h-4 w-4" />}
              title={t('mig.noSources')}
              action={
                <Button size="sm" variant="primary" onClick={onAddSource}>
                  <Plus className="h-3.5 w-3.5" />
                  {t('mig.addBtn')}
                </Button>
              }
            />
          ) : (
            <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {sources.map((src) => {
                const selected = selectedSourceId === src.id;
                const testRes = testResults[src.id];
                return (
                  <div
                    key={src.id}
                    className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3"
                    style={{
                      borderColor: 'var(--border-subtle)',
                      backgroundColor: selected ? 'var(--bg-active)' : undefined,
                    }}
                  >
                    <div className="flex min-w-0 flex-wrap items-center gap-2.5">
                      <span className="text-[13px] font-medium" style={{ color: 'var(--text-primary)' }}>
                        {src.name}
                      </span>
                      <span
                        className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
                        style={{
                          borderColor: 'var(--border-subtle)',
                          backgroundColor: 'var(--bg-subtle)',
                          color: 'var(--text-secondary)',
                        }}
                      >
                        {src.driver}
                      </span>
                      <span className="inline-flex items-center gap-1 font-mono text-xs" style={{ color: 'var(--text-muted)' }}>
                        <span className="truncate">{src.baseUrl}</span>
                        <CopyButton value={src.baseUrl} />
                      </span>
                      {src.hasPassword && (
                        <CredentialStatusBadge
                          configured
                          label={t('cred.passwordEncrypted')}
                          size="xs"
                        />
                      )}
                      {src.hasBearerToken && (
                        <CredentialStatusBadge
                          configured
                          label={t('cred.bearerTokenEncrypted')}
                          size="xs"
                        />
                      )}
                      {!src.hasPassword && !src.hasBearerToken && (
                        <CredentialStatusBadge
                          configured={false}
                          unconfiguredLabel={t('cred.noAuthConfigured')}
                          size="xs"
                        />
                      )}
                      {testRes && (
                        <StatusBadge tone={testRes.ok ? 'success' : 'danger'}>
                          {testRes.ok ? t('mig.reachable') : testRes.message}
                        </StatusBadge>
                      )}
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <Button
                        size="sm"
                        variant="secondary"
                        disabled={testingId === src.id}
                        onClick={() => testSrcMut.mutate(src.id)}
                      >
                        <PlugZap className="h-3 w-3" /> {t('mig.test')}
                      </Button>
                      <Button
                        size="sm"
                        variant="secondary"
                        disabled={preflightMut.isPending}
                        onClick={() => preflightMut.mutate({ id: src.id, name: src.name })}
                      >
                        <Activity className="h-3 w-3" /> {t('mig.preflight')}
                      </Button>
                      <Button
                        size="sm"
                        variant="secondary"
                        onClick={() => setSelectedSourceId(src.id)}
                        style={
                          selected
                            ? {
                                borderColor: 'var(--accent)',
                                color: 'var(--accent-text)',
                              }
                            : undefined
                        }
                      >
                        {t('mig.discover')}
                      </Button>
                      <button
                        type="button"
                        onClick={() => setPendingDeleteSource({ id: src.id, name: src.name })}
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
              })}
            </div>
          )}

          {preflightReport && (
            <div
              className="border-t"
              style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
            >
              <div
                className="flex flex-wrap items-center justify-between gap-2 border-b px-6 py-2.5 text-xs"
                style={{ borderColor: 'var(--border-subtle)' }}
              >
                <div className="flex flex-wrap items-center gap-2.5">
                  <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {t('mig.preflightTitle')} · {preflightSourceName}
                  </span>
                  <StatusBadge tone={preflightReport.reachable ? 'success' : 'danger'}>
                    {preflightReport.reachable ? t('mig.reachable') : t('mig.unreachable')}
                  </StatusBadge>
                  {(preflightReport.server || preflightReport.version) && (
                    <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {[preflightReport.server, preflightReport.version].filter(Boolean).join(' · ')}
                    </span>
                  )}
                </div>
                <button
                  type="button"
                  onClick={() => setPreflightReport(null)}
                  aria-label={t('common.close')}
                  title={t('common.close')}
                  className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
                  style={{ color: 'var(--text-muted)' }}
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
              <div
                className="grid grid-cols-2 divide-y sm:grid-cols-5 sm:divide-x sm:divide-y-0"
                style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
              >
                <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                  <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    {t('mig.topologyCounts')}
                  </div>
                  <div className="tabular-nums mt-0.5 text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {preflightReport.hostedCount} / {preflightReport.proxyCount} / {preflightReport.groupCount}
                  </div>
                </div>
                <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                  <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.preflightSupported')}</div>
                  <div className="tabular-nums mt-0.5 text-sm font-semibold" style={{ color: 'var(--status-success-text)' }}>
                    {preflightReport.supportedCount}
                  </div>
                </div>
                <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                  <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.preflightUnsupported')}</div>
                  <div className="tabular-nums mt-0.5 text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {preflightReport.unsupportedCount}
                  </div>
                </div>
                <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                  <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.preflightTopologyApi')}</div>
                  <div className="mt-0.5 text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                    {preflightReport.repositorySettingsReadable ? t('common.enabled') : t('common.disabled')}
                  </div>
                </div>
                <div className="px-6 py-2.5" style={{ borderColor: 'var(--border-subtle)' }}>
                  <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{t('mig.preflightSecurityApi')}</div>
                  <div className="mt-0.5 text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                    {preflightReport.securityApiReadable ? t('common.enabled') : t('common.disabled')}
                  </div>
                </div>
              </div>
              {(preflightReport.warnings ?? []).length > 0 && (
                <div
                  className="border-t px-6 py-2.5 text-xs"
                  style={{ borderColor: 'var(--border-subtle)', color: 'var(--status-warning-text)' }}
                >
                  {(preflightReport.warnings ?? []).join(' · ')}
                </div>
              )}
            </div>
          )}
        </section>

        {children}
      </Tabs.Content>

      <ConfirmDialog
        open={Boolean(pendingDeleteSource)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteSource(null);
        }}
        title={t('confirm.deleteSourceTitle')}
        description={t('confirm.deleteSourceDesc')}
        targetName={pendingDeleteSource?.name}
        confirmLabel={t('common.delete')}
        loading={deleteSrcMut.isPending}
        onConfirm={() => {
          if (pendingDeleteSource) deleteSrcMut.mutate(pendingDeleteSource.id);
        }}
      />
    </>
  );
}
