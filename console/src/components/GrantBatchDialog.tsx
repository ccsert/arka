import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { batchRepositoryGrants, listTeams, listUsers } from '../client/sdk.gen';
import type { Repository, RepositoryAccessSource, User, RepositoryGrantBatchRequest } from '../client/types.gen';
import { ApiError, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { Button } from './ui/Button';
import { ErrorState } from './ui/ErrorState';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';
import { AppSelect } from './ui/Select';
import { AppSwitch } from './ui/Switch';
import { useToast } from './ui/Toast';

const permissions = ['read', 'write', 'admin', 'none'] as const;
type Permission = RepositoryGrantBatchRequest['permission'];

export function GrantBatchDialog({ repos, close, user, existing, onSaved }: {
  repos: Repository[]; close: () => void; user?: User; existing?: RepositoryAccessSource; onSaved?: () => void;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const [team, setTeam] = useState(false);
  const [subject, setSubject] = useState(user?.id ?? '');
  const [permission, setPermission] = useState<Permission>(existing?.permission ?? 'read');
  const [prefix, setPrefix] = useState(existing?.pathPrefix ?? '');
  const [confirmed, confirm] = useState(false);
  const users = useQuery({ queryKey: ['users'], staleTime: 0, enabled: !team && !user, queryFn: async () => unwrap(await listUsers()) });
  const teams = useQuery({ queryKey: ['teams'], staleTime: 0, enabled: team, queryFn: async () => unwrap(await listTeams()) });
  const subjects = team ? teams : users;
  const options = team
    ? (teams.data?.items ?? []).map((item) => ({ value: item.id, label: item.name }))
    : (users.data?.items ?? []).map((item) => ({ value: item.id, label: item.username, description: item.displayName }));
  const selected = user ? { label: user.username } : options.find((o) => o.value === subject);
  const label = (p: Permission) => t(`grantBatch.${p}`);
  const invalid = (permission === 'admin' && prefix !== '') || prefix !== prefix.trim() || prefix.startsWith('/');
  const review = useMutation({
    mutationFn: async (body: RepositoryGrantBatchRequest) => unwrap(await batchRepositoryGrants({ body })),
    onError: (err) => toast.apiError(err),
  });
  const apply = useMutation({
    mutationFn: async (body: RepositoryGrantBatchRequest) => unwrap(await batchRepositoryGrants({ body })),
    onSuccess: (result) => {
      toast.success(t('grantBatch.saved', { count: result.changed }));
      close();
      onSaved?.();
    },
    onError: (err) => {
      review.reset();
      confirm(false);
      if (err instanceof ApiError && err.status === 409) toast.error(t('grantBatch.conflict'));
      else toast.apiError(err);
    },
    onSettled: () => {
      for (const r of repos) void qc.invalidateQueries({ queryKey: ['repository', r.id] });
      void qc.invalidateQueries({ queryKey: ['repositories'] });
      void qc.invalidateQueries({ queryKey: ['audits'] });
      void qc.invalidateQueries({ queryKey: ['access-review'] });
      void qc.invalidateQueries({ queryKey: ['user-access'] });
    },
  });
  const busy = review.isPending || apply.isPending;
  const diff = review.data;
  const changed = !!existing && !!diff && (diff.items?.[0]?.grantId !== existing.grantId || diff.items?.[0]?.before !== existing.permission);
  const title = user ? t(existing ? 'account.edit' : 'account.add') + ' · ' + user.username : t('grantBatch.title');
  function submit() {
    if (changed || !diff || !review.variables || !confirmed || !diff.items?.length || !diff.changed) return;
    apply.mutate({ ...review.variables, mode: 'apply', targets: diff.items.map(({ repoId, grantId, before, impactRevision }) => ({ repoId, grantId, before, impactRevision })) });
  }
  return <Modal open size="xl" title={title} description={t(user ? 'account.scope' : 'grantBatch.scope')}
    onOpenChange={(open) => { if (!open && !busy) close(); }}>
    <div className="space-y-4">
      <div className="grid gap-3 sm:grid-cols-2">
        {!user && <><AppSelect label={t('grantBatch.type')} value={team ? 'team' : 'user'} disabled={busy || Boolean(diff)}
          onValueChange={(v) => { setTeam(v === 'team'); setSubject(''); }}
          options={['user', 'team'].map((v) => ({ value: v, label: v === 'team' ? t('grantBatch.team') : t('grantBatch.user') }))} />
        <AppSelect key={String(team)} searchable label={t(team ? 'grantBatch.team' : 'grantBatch.user')}
          value={subject} onValueChange={setSubject} options={options} disabled={subjects.isPending || busy || Boolean(diff)} /></>}
        <TextInput label={t('grantBatch.prefix')} value={prefix} onChange={setPrefix} maxLength={256}
          placeholder={t('grantBatch.whole')} disabled={!!existing || busy || Boolean(diff)} />
        <AppSelect label={t('grantBatch.permission')} value={permission} disabled={busy || Boolean(diff)}
          onValueChange={(v) => setPermission(v as Permission)}
          options={permissions.filter((p) => !(user && p === 'none') && !(existing?.pathPrefix && p === 'admin')).map((v) => ({ value: v, label: v === 'none' ? t('grantBatch.revoke') : label(v) }))} />
      </div>
      {!user && subjects.isError && <ErrorState compact error={subjects.error} onRetry={() => void subjects.refetch()} />}
      {invalid && <p role="alert" className="text-xs text-[var(--status-warning-text)]">{t('grantBatch.invalid')}</p>}
      {changed && <p role="alert" className="text-xs text-[var(--status-danger-text)]">{t('grantBatch.conflict')}</p>}
      {diff ? <>
        <p className="text-xs leading-5 text-[var(--text-secondary)]">{t('grantBatch.impactHint')}</p>
        <div className="max-h-60 divide-y divide-[var(--border-subtle)] overflow-y-auto border-y border-[var(--border-subtle)]">
          {diff.items?.map((row) => <div key={row.repoId} className="flex flex-wrap items-center justify-between gap-2 py-2.5 text-xs">
            <span className="break-all font-medium">{row.repoName}</span>
            {row.before === row.after ? <span className="text-[var(--text-muted)]">{label(row.before)} · {t('grantBatch.same')}</span>
              : <span>{label(row.before)} → <strong className="text-[var(--accent-text)]">{label(row.after)}</strong></span>}
            <p className="w-full text-[var(--text-secondary)]">{t('grantBatch.impact', {
              active: row.activeAccounts, changed: row.changedAccounts, remaining: row.remainingAccounts,
            })}</p>
          </div>)}
        </div>
        {!changed && diff.changed > 0 && <AppSwitch checked={confirmed} onCheckedChange={confirm} disabled={busy}
          label={t('grantBatch.confirm', { count: diff.changed, subject: selected?.label ?? subject, scope: diff.pathPrefix || t('grantBatch.whole') })} />}
      </> : <p className="max-h-24 overflow-auto break-all text-xs text-[var(--text-secondary)]">{repos.map((r) => r.name).join(' · ')}</p>}
      <div className="flex flex-wrap justify-end gap-2">
        <Button size="sm" variant="secondary" disabled={busy} onClick={() => { if (!diff) close(); else { review.reset(); confirm(false); } }}>
          {t(diff ? 'common.back' : 'common.cancel')}
        </Button>
        {diff ? <Button size="sm" variant={permission === 'none' || permission === 'admin' ? 'danger' : 'primary'}
          disabled={changed || !confirmed || !diff.changed || busy} onClick={submit}>{t('grantBatch.apply')}</Button>
          : <Button size="sm" disabled={!selected || !repos.length || invalid || busy} onClick={() => review.mutate({
            mode: 'preview', ...(team ? { teamId: subject } : { userId: subject }),
            permission, pathPrefix: prefix, targets: repos.map((r) => ({ repoId: r.id })),
          })}>{t('grantBatch.preview')}</Button>}
      </div>
    </div>
  </Modal>;
}
