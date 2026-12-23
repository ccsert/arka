import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { batchRepositoryGrants } from '../../client/sdk.gen';
import type { AccessFinding, RepositoryGrantBatchRequest } from '../../client/types.gen';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { ErrorState } from '../../components/ui/ErrorState';
import { ApiError, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

export function RevokeGrantDialog({ finding, close, done }: { finding: AccessFinding; close: () => void; done: () => void }) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const body: RepositoryGrantBatchRequest = {
    mode: 'preview', permission: 'none', pathPrefix: finding.pathPrefix,
    userId: finding.userId, teamId: finding.teamId, selectorId: finding.selectorId,
    targets: [{ repoId: finding.repoId! }],
  };
  const preview = useQuery({
    queryKey: ['revoke-grant', finding.grantId], retry: false, staleTime: Infinity, gcTime: 0,
    queryFn: async ({ signal }) => unwrap(await batchRepositoryGrants({ body, signal })),
  });
  const row = preview.data?.items?.[0];
  const matches = !!row && row.before === finding.permission && row.grantId === finding.grantId &&
    row.repoId === finding.repoId && row.repoName === finding.repoName && !!row.impactRevision;
  const remove = useMutation({
    mutationFn: async () => {
      if (!matches) throw new Error(t('grantBatch.conflict'));
      const { repoId, grantId, before, impactRevision } = row;
      return unwrap(await batchRepositoryGrants({ body: { ...body, mode: 'apply', targets: [{ repoId, grantId, before, impactRevision }] } }));
    },
    onSuccess: done,
    onSettled: () => {
      for (const key of [['access-review'], ['audits'], ['repository', finding.repoId], ['repositories'], ['user-access']]) {
        void qc.invalidateQueries({ queryKey: key });
      }
    },
  });
  return <ConfirmDialog open onOpenChange={(open) => { if (!open && !remove.isPending) close(); }}
    title={t('revoke.title')} description={t('revoke.description')} targetName={finding.subject + ' · ' + finding.repoName}
    confirmLabel={t('revoke.apply')} confirmDisabled={!matches || remove.isError}
    confirmCheckboxLabel={matches ? t('revoke.ack') : undefined} loading={remove.isPending}
    onConfirm={() => { if (matches && !remove.isPending && !remove.isError) remove.mutate(); }}>
    <div className="space-y-2 text-xs leading-5">
      <p className="break-all">{t(finding.teamId ? 'grantBatch.team' : 'grantBatch.user')} · {finding.permission && t(`grantBatch.${finding.permission}`)} · {finding.pathPrefix || t('grantBatch.whole')}</p>
      {finding.selector && <code className="block break-all">{finding.selector}</code>}
      {preview.isPending ? <p role="status">{t('common.loading')}</p>
        : preview.isError ? <ErrorState compact error={preview.error} /> : !matches || (remove.error instanceof ApiError && remove.error.status === 409)
          ? <p role="alert">{t('grantBatch.conflict')}</p> : <>
            <p className="font-medium">{t('grantBatch.impact', {
              active: row.activeAccounts, changed: row.changedAccounts, remaining: row.remainingAccounts,
            })}</p>
            <p className="text-[var(--text-secondary)]">{t('grantBatch.impactHint')}</p>
            {remove.isError && <ErrorState compact error={remove.error} />}
          </>}
    </div>
  </ConfirmDialog>;
}
