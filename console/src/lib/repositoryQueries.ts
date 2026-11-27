import { queryOptions, useQuery } from '@tanstack/react-query';
import { listRepositories, listRepositoryAssets } from '../client/sdk.gen';
import { useAuth } from './auth';
import { unwrap } from './api';

export function useRepositoryDirectory(enabled = true) {
  const { principal, loading, hasToken } = useAuth();
  return useQuery({
    queryKey: ['repositories', principal?.userId ?? principal?.username ?? null, principal?.role ?? null],
    enabled: enabled && !loading && (!hasToken || Boolean(principal)),
    staleTime: 15_000,
    queryFn: async () => unwrap(await listRepositories()),
  });
}

export function repositoryAssetPage(id: string, prefix = '', offset = 0) {
  return queryOptions({
    queryKey: ['repository', id, 'assets-paged', prefix, offset],
    queryFn: async () => unwrap(await listRepositoryAssets({
      path: { id }, query: { prefix: prefix || undefined, limit: 50, offset },
    })),
    staleTime: 15_000,
  });
}
