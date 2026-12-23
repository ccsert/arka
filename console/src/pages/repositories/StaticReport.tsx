import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { getRepositoryHtmlReport } from '../../client/sdk.gen';
import { Button } from '../../components/ui/Button';
import { CopyButton } from '../../components/ui/CopyButton';
import { ErrorState } from '../../components/ui/ErrorState';
import { Modal } from '../../components/ui/Modal';
import { unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { useTheme } from '../../lib/theme';
import { ReportBuildJump } from './ReportBuildJump';

export function StaticReport({ repoId, path, index, reports, show, close }: {
  repoId: string; path: string; index: string; reports: string[]; show: (path: string) => void; close: () => void;
}) {
  const { t } = useI18n();
  const [other, compare] = useState('');
  const report = useReport(repoId, path);
  const comparison = useReport(repoId, other);
  const share = new URL(index, window.location.origin);
  share.searchParams.set('report', path.slice(path.lastIndexOf('/') + 1));
  const position = reports.indexOf(path);
  const previous = reports[position - 1];
  const next = position >= 0 ? reports[position + 1] : undefined;
  const consoleURL = new URL(window.location.pathname.startsWith('/directory/') ? '/repositories/' + repoId : window.location.pathname, window.location.origin);
  consoleURL.searchParams.set('tab', 'html');
  const dir = path.slice(0, path.lastIndexOf('/') + 1);
  if (dir) consoleURL.searchParams.set('dir', dir);
  consoleURL.searchParams.set('report', path.slice(dir.length));
  return <Modal open size={other ? "wide" : "2xl"} title={t('directory.report')} description={path}
    onOpenChange={(open) => { if (!open) close(); }}>
    <div className="mb-3 flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--text-secondary)]">
      <span>{t('directory.static')}</span>
      <div className="flex flex-wrap gap-3">
        <CopyButton value={consoleURL.href} label={t('directory.copyPreview')} />
        <CopyButton value={share.href} label={t('directory.copyReport')} />
      </div>
    </div>
    {report.data && <ReportBuildJump key={path} id={repoId} path={path} show={show} compare={compare} />}
    {other && <div className="mb-3 flex flex-wrap items-center justify-between gap-2 text-xs">
      <span role="status">{report.data && comparison.data && t(report.data.sha256 === comparison.data.sha256
        ? 'reports.sameContent' : report.data.fragment === comparison.data.fragment ? 'reports.samePreview' : 'reports.different')}</span>
      <Button size="sm" variant="ghost" onClick={() => compare('')}>{t('reports.stopCompare')}</Button>
    </div>}
    <div className={other ? 'grid gap-3 md:grid-cols-2' : ''}>
      <ReportFrame report={report} title={t('directory.report')} label={other ? path : ''} />
      {other && <ReportFrame report={comparison} title={t('reports.second')} label={other} />}
    </div>
    {!other && reports.length > 1 && position >= 0 && <div className="mt-3 flex flex-wrap items-center justify-between gap-2 text-xs">
      <Button size="sm" variant="secondary" disabled={!previous} onClick={() => previous && show(previous)}>{t('directory.previous')}</Button>
      <span>{t('directory.reportPosition', { position: position + 1, count: reports.length })}</span>
      <Button size="sm" variant="secondary" disabled={!next} onClick={() => next && show(next)}>{t('directory.next')}</Button>
    </div>}
  </Modal>;
}

function useReport(repoId: string, path: string) {
  return useQuery({
    enabled: !!path,
    queryKey: ['repository', repoId, 'html-report', path],
    queryFn: async ({ signal }) => unwrap(await getRepositoryHtmlReport({
      path: { id: repoId }, query: { path }, signal,
    })),
    gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false,
  });
}

function ReportFrame({ report, title, label }: { report: ReturnType<typeof useReport>; title: string; label: string }) {
  const { t, locale } = useI18n();
  const { resolved } = useTheme();
  return <section className="min-w-0">
    {label && <div className="mb-2 flex flex-wrap items-center justify-between gap-1 text-xs">
      <span className="break-all font-medium">{label}</span>
      {report.data && <code title={report.data.sha256} className="text-[var(--text-muted)]">{report.data.sha256.slice(0, 12)}…</code>}
    </div>}
    {report.isPending && <p role="status">{t('common.loading')}</p>}
    {report.isError && <ErrorState compact error={report.error} onRetry={() => void report.refetch()} />}
    {report.data && !report.data.fragment && <p role="status" className="py-6 text-sm">{t('directory.noContent')}</p>}
    {report.data?.fragment && <iframe title={title} sandbox="" referrerPolicy="no-referrer"
      className="h-[56dvh] w-full rounded-md border border-[var(--border-subtle)]"
      srcDoc={`<!doctype html><html lang="${locale}"><head><meta charset="utf-8">
        <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
        <style>:root{color-scheme:${resolved}}body{font:14px/1.55 system-ui,sans-serif;margin:20px;overflow-wrap:anywhere}
        h1,h2,h3{line-height:1.25}h1:first-child{margin-top:0}table{width:100%;border-collapse:collapse}
        td,th{border:1px solid color-mix(in srgb,CanvasText 18%,transparent);padding:8px;text-align:left}
        th,pre{background:color-mix(in srgb,CanvasText 6%,Canvas)}pre{padding:12px;overflow:auto}</style>
      </head><body>${report.data.fragment}</body></html>`} />}
  </section>;
}
