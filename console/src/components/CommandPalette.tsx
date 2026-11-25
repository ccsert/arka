import { useEffect, useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import { useQuery } from '@tanstack/react-query';
import {
  ArrowLeftRight,
  Compass,
  Database,
  FileClock,
  HardDrive,
  KeyRound,
  Languages,
  LayoutDashboard,
  ListChecks,
  Moon,
  Search,
  Sliders,
  Sun,
} from 'lucide-react';
import { listRepositories } from '../client/sdk.gen';
import { unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import { useTheme } from '../lib/theme';
import { FormatIcon } from './ui/FormatIcon';

interface CommandItem {
  id: string;
  group: string;
  label: string;
  meta?: string;
  icon: React.ReactNode;
  run: () => void;
}

export function CommandPalette({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const navigate = useNavigate();
  const { principal } = useAuth();
  const { t, locale, toggleLocale } = useI18n();
  const { setMode } = useTheme();
  const [query, setQuery] = useState('');
  const [activeIdx, setActiveIdx] = useState(0);

  const isAuth = Boolean(principal?.authenticated);

  const reposQuery = useQuery({
    queryKey: ['cmdk', 'repositories'],
    enabled: open,
    queryFn: async () => unwrap(await listRepositories()),
  });

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        onOpenChange(!open);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, onOpenChange]);

  const items = useMemo<CommandItem[]>(() => {
    const go = (to: string) => {
      onOpenChange(false);
      setQuery('');
      navigate(to);
    };

    const nav: CommandItem[] = isAuth
      ? [
          { id: 'nav-overview', group: 'Navigate', label: t('nav.overview'), icon: <LayoutDashboard className="h-3.5 w-3.5" />, run: () => go('/') },
          { id: 'nav-repos', group: 'Navigate', label: t('nav.repositories'), icon: <Database className="h-3.5 w-3.5" />, run: () => go('/repositories') },
          { id: 'nav-pools', group: 'Navigate', label: t('nav.storagePools'), icon: <HardDrive className="h-3.5 w-3.5" />, run: () => go('/storage-pools') },
          { id: 'nav-jobs', group: 'Navigate', label: t('nav.jobs'), icon: <ListChecks className="h-3.5 w-3.5" />, run: () => go('/jobs') },
          { id: 'nav-mig', group: 'Navigate', label: t('nav.migrations'), icon: <ArrowLeftRight className="h-3.5 w-3.5" />, run: () => go('/migrations') },
          { id: 'nav-plat', group: 'Navigate', label: t('nav.platform'), icon: <Sliders className="h-3.5 w-3.5" />, run: () => go('/platform') },
          { id: 'nav-access', group: 'Navigate', label: t('nav.access'), icon: <KeyRound className="h-3.5 w-3.5" />, run: () => go('/access') },
          { id: 'nav-audits', group: 'Navigate', label: t('nav.audits'), icon: <FileClock className="h-3.5 w-3.5" />, run: () => go('/audits') },
          { id: 'nav-public', group: 'Navigate', label: t('nav.publicBrowse'), icon: <Compass className="h-3.5 w-3.5" />, run: () => go('/public') },
        ]
      : [
          { id: 'nav-public', group: 'Navigate', label: t('nav.publicBrowse'), icon: <Compass className="h-3.5 w-3.5" />, run: () => go('/public') },
          { id: 'nav-login', group: 'Navigate', label: t('nav.signIn'), icon: <KeyRound className="h-3.5 w-3.5" />, run: () => go('/login') },
        ];

    const repos: CommandItem[] = (reposQuery.data?.items ?? [])
      .filter((r) => isAuth || r.anonymousRead)
      .map((r) => ({
        id: `repo-${r.id}`,
        group: 'Repositories',
        label: r.name,
        meta: `${r.format} · ${r.type}`,
        icon: <FormatIcon format={r.format} size="sm" />,
        run: () => go(isAuth ? `/repositories/${r.id}` : `/public/repositories/${r.id}`),
      }));

    const prefs: CommandItem[] = [
      {
        id: 'theme-light',
        group: 'Preferences',
        label: t('theme.light'),
        icon: <Sun className="h-3.5 w-3.5" />,
        run: () => {
          setMode('light');
          onOpenChange(false);
        },
      },
      {
        id: 'theme-dark',
        group: 'Preferences',
        label: t('theme.dark'),
        icon: <Moon className="h-3.5 w-3.5" />,
        run: () => {
          setMode('dark');
          onOpenChange(false);
        },
      },
      {
        id: 'lang-toggle',
        group: 'Preferences',
        label: locale === 'zh-CN' ? 'Switch to English' : '切换为简体中文',
        icon: <Languages className="h-3.5 w-3.5" />,
        run: () => {
          toggleLocale();
          onOpenChange(false);
        },
      },
    ];

    const all = [...nav, ...repos, ...prefs];
    const q = query.trim().toLowerCase();
    if (!q) return all;
    return all.filter(
      (it) =>
        it.label.toLowerCase().includes(q) ||
        (it.meta ?? '').toLowerCase().includes(q) ||
        it.group.toLowerCase().includes(q),
    );
  }, [isAuth, locale, navigate, onOpenChange, query, reposQuery.data, setMode, t, toggleLocale]);

  useEffect(() => {
    setActiveIdx(0);
  }, [query, open]);

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-50 bg-black/45" />
        <Dialog.Content
          aria-label="Command palette"
          className="lin-dialog fixed top-[18%] left-1/2 z-50 w-full max-w-lg -translate-x-1/2 overflow-hidden rounded-xl"
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown') {
              e.preventDefault();
              setActiveIdx((i) => Math.min(i + 1, Math.max(0, items.length - 1)));
            } else if (e.key === 'ArrowUp') {
              e.preventDefault();
              setActiveIdx((i) => Math.max(i - 1, 0));
            } else if (e.key === 'Enter' && items[activeIdx]) {
              e.preventDefault();
              items[activeIdx].run();
            }
          }}
        >
          <Dialog.Title className="sr-only">Command Menu</Dialog.Title>
          <div
            className="flex h-11 items-center gap-2.5 border-b px-3.5"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <Search className="h-4 w-4 shrink-0" style={{ color: 'var(--text-muted)' }} />
            <input
              autoFocus
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t('common.search')}
              className="min-w-0 flex-1 bg-transparent text-sm outline-none placeholder:opacity-50"
              style={{ color: 'var(--text-primary)' }}
            />
            <kbd className="lin-kbd">ESC</kbd>
          </div>

          <div className="max-h-80 overflow-y-auto p-1.5">
            {items.length === 0 ? (
              <div className="py-8 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                No matching commands
              </div>
            ) : (
              items.map((item, idx) => {
                const selected = idx === activeIdx;
                return (
                  <button
                    key={item.id}
                    type="button"
                    onMouseEnter={() => setActiveIdx(idx)}
                    onClick={item.run}
                    className="flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-2.5 py-2 text-left text-[13px] transition-colors"
                    style={{
                      backgroundColor: selected ? 'var(--bg-active)' : 'transparent',
                      color: 'var(--text-primary)',
                    }}
                  >
                    <span className="flex min-w-0 items-center gap-2.5">
                      <span style={{ color: 'var(--text-muted)' }}>{item.icon}</span>
                      <span className="truncate font-medium">{item.label}</span>
                    </span>
                    <span className="shrink-0 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {item.meta ?? item.group}
                    </span>
                  </button>
                );
              })
            )}
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
