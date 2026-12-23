import { useState, type FormEvent } from 'react';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { ChevronDown, ChevronRight, KeyRound, Plus, Terminal, Trash2, X } from 'lucide-react';
import { createMyToken, revokeToken } from '../../client/sdk.gen';
import type { ApiToken, ApiTokenList } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { CopyButton } from '../../components/ui/CopyButton';
import { EmptyState } from '../../components/ui/EmptyState';
import { TextInput } from '../../components/ui/Input';
import { Modal } from '../../components/ui/Modal';
import { NumberInput } from '../../components/ui/NumberInput';
import { SectionToolbar } from '../../components/ui/SectionToolbar';
import { StatusBadge, type StatusTone } from '../../components/ui/StatusBadge';
import { TableSkeleton } from '../../components/ui/TableSkeleton';
import { useToast } from '../../components/ui/Toast';
import { formatDate, unwrap, unwrapVoid } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import type { UseQueryResult } from '@tanstack/react-query';

const EXPIRING_SOON_DAYS = 14;

export function AccessTokensTab({ tokensQuery, username }: { tokensQuery: UseQueryResult<ApiTokenList>; username: string }) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [guideOpen, setGuideOpen] = useState(false);
  const [tokenDialogOpen, setTokenDialogOpen] = useState(false);
  const [pendingRevokeToken, setPendingRevokeToken] = useState<{ id: string; name: string } | null>(null);
  // Token form
  const [tokenName, setTokenName] = useState('');
  const [expiresInDays, setExpiresInDays] = useState(90);
  const [newPlaintext, setNewPlaintext] = useState('');

  const createTokMut = useMutation({
    mutationFn: async () =>
      unwrap(await createMyToken({ body: { name: tokenName.trim(), expiresInDays } })),
    onSuccess: (res) => {
      setTokenName('');
      setNewPlaintext(res.plaintext);
      setTokenDialogOpen(false);
      toast.success(t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['tokens'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const revokeMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await revokeToken({ path: { id } })),
    onSuccess: () => {
      setPendingRevokeToken(null);
      toast.success(t('toast.revoked'));
      void qc.invalidateQueries({ queryKey: ['tokens'] });
    },
    onError: (err) => toast.apiError(err),
  });
  const tokens = tokensQuery.data?.items ?? [];
  const getTokenStatus = (tok: ApiToken): { tone: StatusTone; label: string; isInactive: boolean } => {
    if (tok.revokedAt) {
      return { tone: 'neutral', label: t('access.tokenRevoked'), isInactive: true };
    }
    if (tok.expiresAt) {
      const expMs = new Date(tok.expiresAt).getTime();
      const now = Date.now();
      if (expMs <= now) {
        return { tone: 'danger', label: t('access.tokenExpired'), isInactive: true };
      }
      const daysLeft = Math.ceil((expMs - now) / (1000 * 60 * 60 * 24));
      if (daysLeft <= EXPIRING_SOON_DAYS) {
        return {
          tone: 'warning',
          label: t('access.tokenExpiringSoon', { days: daysLeft }),
          isInactive: false,
        };
      }
    }
    return { tone: 'success', label: t('access.tokenActive'), isInactive: false };
  };

  return (
    <>
      <Tabs.Content value="tokens">
        <SectionToolbar
          subtitle={t('access.subtitle')}
          actions={
            tokens.length > 0 ? (
              <Button size="sm" variant="primary" onClick={() => setTokenDialogOpen(true)}>
                <Plus className="h-3.5 w-3.5" />
                {t('access.createToken')}
              </Button>
            ) : undefined
          }
        />

        {newPlaintext && (
          <div
            className="flex flex-wrap items-center justify-between gap-2 border-b px-6 py-3 text-xs"
            style={{ backgroundColor: 'var(--accent-soft)', borderColor: 'var(--border-subtle)' }}
          >
            <div className="min-w-0 space-y-0.5">
              <div className="font-medium" style={{ color: 'var(--text-primary)' }}>
                {t('access.copyNotice')}
              </div>
              <div className="break-all font-mono font-semibold" style={{ color: 'var(--accent-text)' }}>
                {newPlaintext}
              </div>
            </div>
            <div className="flex items-center gap-1.5">
              <CopyButton value={newPlaintext} label={t('common.copy')} />
              <button
                type="button"
                onClick={() => setNewPlaintext('')}
                aria-label={t('common.close')}
                title={t('common.close')}
                className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        )}

        <div className="lin-records overflow-x-auto">
          <table className="w-full text-left text-[13px]">
            <thead
              className="border-b text-[11px] font-medium uppercase tracking-wider"
              style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
            >
              <tr>
                <th className="whitespace-nowrap px-6 py-2.5">{t('access.tokenColName')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('access.tokenColStatus')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('access.tokenColScopes')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('access.tokenColExpires')}</th>
                <th className="hidden whitespace-nowrap px-4 py-2.5 md:table-cell">{t('access.tokenColLastUsed')}</th>
                <th className="hidden whitespace-nowrap px-4 py-2.5 lg:table-cell">{t('access.colCreated')}</th>
                <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
              </tr>
            </thead>
                <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                  {tokensQuery.isLoading ? (
                    <TableSkeleton rows={4} columns={7} />
                  ) : tokens.length === 0 ? (
                    <tr>
                      <td colSpan={7}>
                        <EmptyState
                          icon={<KeyRound className="h-4 w-4" />}
                          title={t('access.tokenEmpty')}
                          description={t('access.tokenEmptyDesc')}
                          action={
                            <Button size="sm" variant="primary" onClick={() => setTokenDialogOpen(true)}>
                              <Plus className="h-3.5 w-3.5" />
                              {t('access.createToken')}
                            </Button>
                          }
                        />
                      </td>
                    </tr>
                  ) : (
                    tokens.map((tok) => {
                      const status = getTokenStatus(tok);
                      return (
                        <tr key={tok.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                          <td className="px-6 py-3">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                                {tok.name}
                              </span>
                              <span
                                className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[11px]"
                                style={{
                                  borderColor: 'var(--border-subtle)',
                                  backgroundColor: 'var(--bg-subtle)',
                                  color: 'var(--text-muted)',
                                }}
                              >
                                {tok.tokenPrefix}…
                                <CopyButton value={tok.tokenPrefix} />
                              </span>
                            </div>
                          </td>
                          <td data-label={t('access.tokenColStatus')} className="whitespace-nowrap px-4 py-2.5">
                            <StatusBadge tone={status.tone}>{status.label}</StatusBadge>
                          </td>
                          <td data-label={t('access.tokenColScopes')} className="whitespace-nowrap px-4 py-2.5">
                            {tok.scopes && tok.scopes.length > 0 ? (
                              <div className="flex flex-wrap gap-1">
                                {tok.scopes.map((s) => (
                                  <span
                                    key={s}
                                    className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
                                    style={{
                                      borderColor: 'var(--border-subtle)',
                                      backgroundColor: 'var(--accent-soft)',
                                      color: 'var(--accent-text)',
                                    }}
                                  >
                                    {s}
                                  </span>
                                ))}
                              </div>
                            ) : (
                              <span className="text-xs" style={{ color: 'var(--text-muted)' }}>
                                {t('access.tokenScopeInherited')}
                              </span>
                            )}
                          </td>
                          <td data-label={t('access.tokenColExpires')} className="tabular-nums whitespace-nowrap px-4 py-2.5" style={{ color: 'var(--text-secondary)' }}>
                            {tok.expiresAt ? formatDate(tok.expiresAt) : t('access.tokenNeverExpires')}
                          </td>
                          <td data-label={t('access.tokenColLastUsed')} className="tabular-nums hidden whitespace-nowrap px-4 py-2.5 md:table-cell" style={{ color: 'var(--text-muted)' }}>
                            {tok.lastUsedAt ? formatDate(tok.lastUsedAt) : t('access.tokenNeverUsed')}
                          </td>
                          <td data-label={t('access.colCreated')} className="tabular-nums hidden whitespace-nowrap px-4 py-2.5 lg:table-cell" style={{ color: 'var(--text-muted)' }}>
                            {formatDate(tok.createdAt)}
                          </td>
                          <td className="whitespace-nowrap px-6 py-3 text-right">
                            {tok.revokedAt ? (
                              <span className="text-xs" style={{ color: 'var(--text-muted)' }} title={t('access.tokenRevoked')}>
                                —
                              </span>
                            ) : (
                              <button
                                type="button"
                                onClick={() => setPendingRevokeToken({ id: tok.id, name: tok.name })}
                                className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                                style={{ color: 'var(--text-muted)' }}
                                title={t('common.delete')}
                                aria-label={t('common.delete')}
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </button>
                            )}
                          </td>
                        </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
            </div>

        {/* Collapsible CLI / Package Manager Token Quick Reference */}
        <div className="border-t px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
          <TokenUsageQuickRef
            open={guideOpen}
            onToggle={() => setGuideOpen((v) => !v)}
            username={username}
            tokenPlaceholder={newPlaintext || '<TOKEN>'}
          />
        </div>
      </Tabs.Content>

      {/* Create Token Modal */}
      <Modal open={tokenDialogOpen} onOpenChange={setTokenDialogOpen} title={t('access.createToken')} size="sm">
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            if (!tokenName.trim()) return;
            createTokMut.mutate();
          }}
          className="space-y-3.5"
        >
          <TextInput
            label={t('access.tokenName')}
            value={tokenName}
            onChange={setTokenName}
            required
            placeholder={t('access.tokenPlaceholder')}
          />
          <NumberInput
            label={t('access.tokenExpiresDays')}
            value={expiresInDays}
            onChange={setExpiresInDays}
            min={1}
            max={365}
            unit="d"
          />
          {createTokMut.isError && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {createTokMut.error.message}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setTokenDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={createTokMut.isPending}>
              {t('access.generate')}
            </Button>
          </div>
        </form>
      </Modal>

      <ConfirmDialog
        open={Boolean(pendingRevokeToken)}
        onOpenChange={(open) => {
          if (!open) setPendingRevokeToken(null);
        }}
        title={t('confirm.revokeTokenTitle')}
        description={t('confirm.revokeTokenDesc')}
        targetName={pendingRevokeToken?.name}
        confirmLabel={t('common.confirm')}
        loading={revokeMut.isPending}
        onConfirm={() => {
          if (pendingRevokeToken) revokeMut.mutate(pendingRevokeToken.id);
        }}
      />
    </>
  );
}

function TokenUsageQuickRef({
  open,
  onToggle,
  username,
  tokenPlaceholder,
}: {
  open: boolean;
  onToggle: () => void;
  username: string;
  tokenPlaceholder: string;
}) {
  const { t } = useI18n();
  const origin = window.location.origin;
  const hostPath = origin.replace(/^https?:\/\//, '');

  const snippets = [
    {
      title: t('access.tokenGuideCli'),
      code: `arkactl --server ${origin} --token "${tokenPlaceholder}" repos list`,
    },
    {
      title: t('access.tokenGuideBearer'),
      code: `curl -H "Authorization: Bearer ${tokenPlaceholder}" ${origin}/api/v1/repositories`,
    },
    {
      title: t('access.tokenGuideMaven'),
      code: `<server>\n  <id>arka</id>\n  <username>${username}</username>\n  <password>${tokenPlaceholder}</password>\n</server>`,
    },
    {
      title: t('access.tokenGuideNpm'),
      code: `//${hostPath}/repository/npm-hosted/:_authToken=${tokenPlaceholder}`,
    },
  ];

  return (
    <section
      className="overflow-hidden rounded-lg border"
      style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
    >
      <button
        type="button"
        onClick={onToggle}
        className="flex w-full cursor-pointer items-center justify-between gap-2 px-5 py-3 text-left transition-colors hover:bg-[var(--bg-hover)]"
        style={{ backgroundColor: 'var(--bg-subtle)' }}
      >
        <div className="flex items-center gap-2">
          <Terminal className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
          <span className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
            {t('access.tokenGuideTitle')}
          </span>
          <span className="hidden text-[11px] sm:inline" style={{ color: 'var(--text-muted)' }}>
            · {t('access.tokenGuideHint')}
          </span>
        </div>
        {open ? (
          <ChevronDown className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
        ) : (
          <ChevronRight className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
        )}
      </button>

      {open && (
        <div
          className="grid grid-cols-1 gap-3 border-t p-5 md:grid-cols-2"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          {snippets.map((item) => (
            <div
              key={item.title}
              className="rounded-md border p-3"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
            >
              <div className="mb-1.5 flex items-center justify-between gap-2">
                <span className="text-[11px] font-medium" style={{ color: 'var(--text-secondary)' }}>
                  {item.title}
                </span>
                <CopyButton value={item.code} label={t('common.copy')} />
              </div>
              <pre
                className="overflow-x-auto rounded border px-2.5 py-2 font-mono text-[11px] leading-relaxed"
                style={{
                  backgroundColor: 'var(--bg-code)',
                  borderColor: 'var(--border-subtle)',
                  color: 'var(--text-code)',
                }}
              >
                {item.code}
              </pre>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
