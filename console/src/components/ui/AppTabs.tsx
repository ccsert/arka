import type { ReactNode } from 'react';
import * as Tabs from '@radix-ui/react-tabs';

export function AppTabsList({
  children,
  className = '',
}: {
  children: ReactNode;
  className?: string;
}) {
  return (
    <Tabs.List
      className={`flex shrink-0 flex-wrap gap-1 border-b px-6 ${className}`}
      style={{
        backgroundColor: 'var(--bg-subtle)',
        borderColor: 'var(--border-subtle)',
      }}
    >
      {children}
    </Tabs.List>
  );
}

export function AppTabTrigger({
  value,
  children,
}: {
  value: string;
  children: ReactNode;
}) {
  return (
    <Tabs.Trigger
      value={value}
      className="cursor-pointer whitespace-nowrap rounded-t-md border-b-2 border-transparent px-3 py-2.5 text-xs font-medium text-[var(--text-muted)] transition-colors hover:text-[var(--text-primary)] data-[state=active]:border-[var(--accent)] data-[state=active]:text-[var(--text-primary)]"
    >
      {children}
    </Tabs.Trigger>
  );
}

export function AppSubTabTrigger({
  value,
  children,
}: {
  value: string;
  children: ReactNode;
}) {
  return (
    <Tabs.Trigger
      value={value}
      className="cursor-pointer whitespace-nowrap rounded-md px-2.5 py-1.5 text-xs font-medium text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] data-[state=active]:bg-[var(--bg-active)] data-[state=active]:text-[var(--text-primary)]"
    >
      {children}
    </Tabs.Trigger>
  );
}
