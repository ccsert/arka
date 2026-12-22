import { useQuery } from '@tanstack/react-query';
import { getRepositoryHtmlReport } from '../../client/sdk.gen';
import { CopyButton } from '../../components/ui/CopyButton';
import { ErrorState } from '../../components/ui/ErrorState';
import { Modal } from '../../components/ui/Modal';
import { unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { useTheme } from '../../lib/theme';

export function StaticReport({ repoId, path, index, close }: {
  repoId: string; path: string; index: string; close: () => void;
}) {
  const { t, locale } = useI18n();
  const { resolved } = useTheme();
  const report = useQuery({
    queryKey: ['repository', repoId, 'html-report', path],
    queryFn: async ({ signal }) => unwrap(await getRepositoryHtmlReport({
      path: { id: repoId }, query: { path }, signal,
    })),
    gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false,
  });
  const share = new URL(index, window.location.origin);
  share.searchParams.set('report', path.slice(path.lastIndexOf('/') + 1));
  return <Modal open size="2xl" title={t('directory.report')} description={path}
    onOpenChange={(open) => { if (!open) close(); }}>
    <div className="mb-3 flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--text-secondary)]">
      {t('directory.static')}
      <CopyButton value={share.href} label={t('directory.copyReport')} />
    </div>
    {report.isPending && <p role="status">{t('common.loading')}</p>}
    {report.isError && <ErrorState compact error={report.error} onRetry={() => void report.refetch()} />}
    {report.data && !report.data.fragment && <p role="status" className="py-6 text-sm">{t('directory.noContent')}</p>}
    {report.data?.fragment && <iframe title={t('directory.report')} sandbox="" referrerPolicy="no-referrer"
      className="h-[56dvh] w-full rounded-md border border-[var(--border-subtle)]"
      srcDoc={`<!doctype html><html lang="${locale}"><head><meta charset="utf-8">
        <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
        <style>:root{color-scheme:${resolved}}body{font:14px/1.55 system-ui,sans-serif;margin:20px;overflow-wrap:anywhere}
        h1,h2,h3{line-height:1.25}h1:first-child{margin-top:0}table{width:100%;border-collapse:collapse}
        td,th{border:1px solid color-mix(in srgb,CanvasText 18%,transparent);padding:8px;text-align:left}
        th,pre{background:color-mix(in srgb,CanvasText 6%,Canvas)}pre{padding:12px;overflow:auto}</style>
      </head><body>${report.data.fragment}</body></html>`} />}
  </Modal>;
}
