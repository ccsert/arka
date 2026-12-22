import type { ReactNode } from 'react';

export function RepositoryPanel({ children, divided = false }: { children: ReactNode; divided?: boolean }) {
  return <div className={
    'w-full min-w-0 max-w-[84rem] ' +
    (divided ? 'divide-y divide-[var(--border-subtle)]' : 'space-y-5 px-4 py-5 sm:px-6')
  }>{children}</div>;
}

export const repositorySection = 'min-w-0 space-y-4 px-4 py-5 sm:px-6';
