import { useQuery, type QueryClient } from '@tanstack/react-query';

// A preview can outlive the visible tab. Even a same-size overwrite changes
// the reviewed inputs, so file totals alone cannot identify stale plans.
const key = (id: string) => ['repository', id, 'retention-inputs'] as const;

export function retentionInputsChanged(client: QueryClient, id: string) {
  client.setQueryData<number>(key(id), (revision) => (revision ?? 0) + 1);
}

export function useRetentionRevision(id: string) {
  return useQuery({ queryKey: key(id), enabled: false, initialData: 0, queryFn: () => 0 }).data;
}
