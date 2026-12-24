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
      className={`lin-tabs flex shrink-0 flex-wrap items-center gap-1.5 border-b py-2 xl:gap-x-6 xl:gap-y-0 xl:py-0 ${className}`}
      style={{
        backgroundColor: 'var(--bg-surface)',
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
      className="cursor-pointer whitespace-nowrap rounded-md px-2.5 py-1.5 text-[13px] font-medium text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] data-[state=active]:bg-[var(--accent-soft)] data-[state=active]:text-[var(--accent-text)] xl:rounded-none xl:border-b-2 xl:border-transparent xl:px-0 xl:py-2 xl:hover:bg-transparent xl:data-[state=active]:border-[var(--accent)] xl:data-[state=active]:bg-transparent"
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
      className="cursor-pointer whitespace-nowrap rounded-md px-2.5 py-1.5 text-xs font-medium text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] data-[state=active]:bg-[var(--accent-soft)] data-[state=active]:text-[var(--accent-text)]"
    >
      {children}
    </Tabs.Trigger>
  );
}
