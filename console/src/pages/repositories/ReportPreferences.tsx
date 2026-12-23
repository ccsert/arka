import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { House } from 'lucide-react';
import { Link } from 'react-router-dom';
import { getReportSettings, listRepositoryReports, listTeams, saveReportSettings, saveTeamReportHome } from '../../client/sdk.gen';
import type { ReportSettings, SaveReportSettingsRequest, TeamReportHome } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ErrorState } from '../../components/ui/ErrorState';
import { Modal } from '../../components/ui/Modal';
import { AppSelect } from '../../components/ui/Select';
import { useToast } from '../../components/ui/Toast';
import { ApiError, unwrap, unwrapVoid } from '../../lib/api';
import { useAuth } from '../../lib/auth';
import { useI18n } from '../../lib/i18n';
import { isPlatformAdmin } from '../../lib/m2Payloads';
import { maxFavorites, parsePreferences, remainingPreferences, type ReportPreferences } from '../../lib/reportPreferences';

function useSettings(id: string, key: string) {
  return useQuery({
    queryKey: ['repository', id, 'report-settings', key], enabled: !!key, gcTime: 0, staleTime: 0, retry: false,
    queryFn: async ({ signal }) => unwrap(await getReportSettings({ path: { id }, signal })),
  });
}

export function ReportHomeLink({ id, directory }: { id: string; directory: string }) {
  const { t } = useI18n();
  const { principal } = useAuth();
  const settings = useSettings(id, principal?.userId ?? '');
  if (!settings.isSuccess) return null;
  const links = settings.data.items.filter((h) => h.path);
  const personal = settings.data.home;
  const href = (path: string) => directory + '&catalog=1&preview=' + encodeURIComponent(path);
  return <>
    {personal && <Link className="inline-flex items-center gap-1 text-[var(--accent-text)] hover:underline" to={href(personal)}>
      <House className="size-3.5" />{t('reports.openHome')}
    </Link>}
    {links.map((h) => <Link key={h.teamId} className="break-all text-[var(--accent-text)] hover:underline" to={href(h.path!)}>
      {t('reports.teamLink', { name: h.teamName })}
    </Link>)}
  </>;
}

function legacyPreferences(key: string) {
  try { return parsePreferences(key ? localStorage.getItem(key) : null); }
  catch { return parsePreferences(null); }
}

export function useReportPreferences(id: string, userId: string) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const settings = useSettings(id, userId);
  const current = settings.isSuccess ? settings.data : undefined;
  const prefs = { home: current?.home ?? '', favorites: current?.favorites ?? [] };
  const legacyKey = userId ? 'arka.reports.' + userId + '.' + id : '';
  const [legacy, setLegacy] = useState(() => legacyPreferences(legacyKey));
  const refresh = () => qc.invalidateQueries({ queryKey: ['repository', id, 'report-settings'] });
  const mutation = useMutation({
    mutationFn: async ({ body, migrate }: { body: SaveReportSettingsRequest; migrate: boolean }) => {
      if (migrate) {
        const verify = async (paths: string[]) => paths.length ? (unwrap(await listRepositoryReports({
          path: { id }, query: { paths },
        })).items ?? []).filter((r) => paths.includes(r.path)) : [];
        const files = await verify(legacy.favorites);
        const favorites = Array.from(new Set([...body.favorites, ...files.map((file) => file.path)]));
        const home = body.home || (!current?.unavailableHome && legacy.home
          ? (await verify([legacy.home])).find((file) => file.previewable)?.path : undefined);
        body = { ...body, favorites, home };
      }
      if (body.favorites.length + (body.prune ? 0 : current?.unavailableFavorites ?? 0) > maxFavorites) return false;
      unwrapVoid(await saveReportSettings({ path: { id }, body }));
      return body;
    },
    onSuccess: async (saved, { migrate }) => {
      if (!saved) { toast.error(t('reports.full')); return; }
      if (migrate) {
        try {
          const left = remainingPreferences(legacyPreferences(legacyKey), saved);
          setLegacy(left);
          if (left.home || left.favorites.length) {
            localStorage.setItem(legacyKey, JSON.stringify(left));
            toast.info(t('reports.importPartial'));
          } else {
            localStorage.removeItem(legacyKey);
            toast.success(t('reports.imported'));
          }
        } catch { toast.error(t('reports.saveError')); }
      }
      await refresh();
    },
    onError: async (err) => {
      if (err instanceof ApiError && err.status === 409) toast.error(t('reports.conflict'));
      else toast.apiError(err);
      await refresh();
    },
  });
  const save = (value: ReportPreferences, prune = false, migrate = false) => {
    if (current && !mutation.isPending) mutation.mutate({ body: { ...value, revision: current.revision, prune }, migrate });
  };
  const toggle = (path: string) => {
    const items = prefs.favorites;
    save({ ...prefs, favorites: items.includes(path) ? items.filter((p) => p !== path) : [...items, path] });
  };
  return { settings, current, prefs, save, toggle, busy: mutation.isPending,
    canImport: Boolean(legacy.home || legacy.favorites.length) };
}

export function TeamHomeDialog({ id, path, settings, close }: {
  id: string; path: string; settings: ReportSettings; close: () => void;
}) {
  const { t } = useI18n();
  const { principal } = useAuth();
  const qc = useQueryClient();
  const toast = useToast();
  const [teamId, select] = useState('');
  const teams = useQuery({
    queryKey: ['teams'], enabled: isPlatformAdmin(principal), staleTime: 0,
    queryFn: async ({ signal }) => unwrap(await listTeams({ signal })),
  });
  const [reviewed] = useState(settings.items);
  const before: TeamReportHome | undefined = reviewed.find((item) => item.teamId === teamId);
  const save = useMutation({
    mutationFn: async () => unwrapVoid(await saveTeamReportHome({
      path: { id }, body: { teamId, revision: before?.revision ?? 0, path },
    })),
    onSuccess: () => { toast.success(t('reports.teamSaved')); close(); },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) { toast.error(t('reports.conflict')); close(); }
      else toast.apiError(err);
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: ['repository', id, 'report-settings'] }),
  });
  return <Modal open title={t(path ? 'reports.setTeam' : 'reports.clearTeam')} description={t('reports.teamHint')}
    onOpenChange={(open) => { if (!open && !save.isPending) close(); }}>
    <div className="space-y-3 text-xs">
      {teams.isError ? <ErrorState error={teams.error} onRetry={() => void teams.refetch()} /> :
        <AppSelect label={t('grantBatch.team')} disabled={save.isPending} searchable value={teamId} onValueChange={select}
          options={(teams.data?.items ?? []).filter((team) => path || reviewed.some((h) => h.teamId === team.id && h.path))
            .map((team) => ({ value: team.id, label: team.name }))} />}
      {before?.path && <p>{t('reports.current')} · <code className="break-all">{before.path}</code></p>}
      {path && <p>{t('reports.nextHome')} · <code className="break-all">{path}</code></p>}
      <div className="flex justify-end gap-2">
        <Button size="sm" variant="secondary" disabled={save.isPending} onClick={close}>{t('common.cancel')}</Button>
        <Button size="sm" disabled={!teamId || save.isPending || before?.path === path || (!path && !before?.path)}
          onClick={() => save.mutate()}>{t(path ? 'common.save' : 'reports.clearTeam')}</Button>
      </div>
    </div>
  </Modal>;
}
