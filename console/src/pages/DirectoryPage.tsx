import { useEffect } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { ArrowLeft } from 'lucide-react';
import { getRepository } from '../client/sdk.gen';
import { getStoredToken, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { directoryLink } from '../lib/directoryLinks';
import { ErrorState } from '../components/ui/ErrorState';
import { RouteFallback } from '../components/ui/RouteFallback';
import { ThemeLangControls } from '../components/ui/Button';
import { RepositoryDirectory } from './repositories/RepositoryDirectory';

export function DirectoryPage() {
  const { id = '' } = useParams();
  const [params] = useSearchParams();
  const { t } = useI18n();
  const dir = params.get('dir') ?? '';
  const repo = useQuery({
    queryKey: ['repository', id], retry: false,
    queryFn: async ({ signal }) => unwrap(await getRepository({ path: { id }, signal })),
  });

  // Drop the previous account's rendered data on logout or a change of account in another tab.
  useEffect(() => {
    const session = getStoredToken();
    const sync = () => { if (session !== getStoredToken()) window.location.reload(); };
    window.addEventListener('storage', sync);
    window.addEventListener('pageshow', sync);
    return () => {
      window.removeEventListener('storage', sync);
      window.removeEventListener('pageshow', sync);
    };
  }, []);

  return <main className="h-dvh overflow-y-auto bg-[var(--bg-surface)]">
    <header className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-4 py-3 md:px-6">
      <Link className="inline-flex min-w-0 items-center gap-2 text-sm font-semibold hover:underline"
        to={'/repositories/' + encodeURIComponent(id) + directoryLink(dir)}>
        <ArrowLeft size={15} />{t('directory.back')}
      </Link>
      <ThemeLangControls />
    </header>
    {repo.isPending ? <RouteFallback /> : repo.isError ? <ErrorState error={repo.error} onRetry={() => void repo.refetch()} /> :
      <RepositoryDirectory key={repo.data.id + dir} repo={repo.data} publicMode={false} manageHolds={false} standalone />}
  </main>;
}
