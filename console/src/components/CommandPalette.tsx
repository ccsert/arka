import { artifactLabel } from '../lib/artifactLabel';
import { repositoryResultHref, useRepositoryDirectory } from '../lib/repositoryQueries';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import { useQuery } from '@tanstack/react-query';
import {
  ArrowLeftRight,
  Compass,
  Database,
  FileCode2,
  FileClock,
  HardDrive,
  KeyRound,
  Languages,
  Layers,
  LayoutDashboard,
  ListChecks,
  ScanSearch,
  Archive,
  ArchiveRestore,
  Moon,
  Search,
  Sliders,
  Sun,
} from 'lucide-react';
import { searchAssets } from '../client/sdk.gen';
import { unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import {
  canAccessAuditsPage,
  canAccessPlatformPage,
  isPlatformAdmin,
} from '../lib/m2Payloads';
import { getCommandShortcutLabel, useDebouncedValue } from '../lib/hooks';
import { useI18n } from '../lib/i18n';
import {
  resolveTransitionOrigin,
  useTheme,
  type ThemeTransitionTrigger,
} from '../lib/theme';
import { FormatIcon } from './ui/FormatIcon';

interface CommandItem {
  id: string;
  group: string;
  label: string;
  meta?: string;
  icon: React.ReactNode;
  run: (trigger?: ThemeTransitionTrigger) => void;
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
  const listRef = useRef<HTMLDivElement | null>(null);

  const debouncedQuery = useDebouncedValue(query.trim(), 250);
  const isAuth = Boolean(principal?.authenticated);
  const isAdmin = isPlatformAdmin(principal);
  const canPlatform = canAccessPlatformPage(principal);
  const canAudits = canAccessAuditsPage(principal);
  const shortcutLabel = getCommandShortcutLabel();

  const reposQuery = useRepositoryDirectory(open);

  const artifactsSearchQuery = useQuery({
    queryKey: ['cmdk', 'artifacts', debouncedQuery],
    enabled: open && debouncedQuery.length >= 2,
    queryFn: async () =>
      unwrap(
        await searchAssets({
          query: {
            q: debouncedQuery,
            view: 'primary',
            order: 'version',
            limit: 5,
            offset: 0,
          },
        }),
      ),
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

    const gNav = t('cmdk.groupNavigate');
    const gRepos = t('cmdk.groupRepositories');
    const gArts = t('cmdk.groupArtifacts');
    const gPrefs = t('cmdk.groupPreferences');

    const nav: CommandItem[] = isAuth
      ? [
          { id: 'nav-overview', group: gNav, label: t('nav.overview'), icon: <LayoutDashboard className="h-3.5 w-3.5" />, run: () => go('/') },
          { id: 'nav-repos', group: gNav, label: t('nav.repositories'), icon: <Database className="h-3.5 w-3.5" />, run: () => go('/repositories') },
          { id: 'nav-builds', group: gNav, label: t('nav.builds'), icon: <Layers className="h-3.5 w-3.5" />, run: () => go('/builds') },
          { id: 'nav-search', group: gNav, label: t('nav.search'), icon: <Search className="h-3.5 w-3.5" />, run: () => go('/search') },
          ...(isAdmin
            ? [
                { id: 'nav-pools', group: gNav, label: t('nav.storagePools'), icon: <HardDrive className="h-3.5 w-3.5" />, run: () => go('/storage-pools') },
                { id: 'nav-asset-review', group: gNav, label: t('nav.assetReview'), icon: <ScanSearch className="h-3.5 w-3.5" />, run: () => go('/asset-review') },
                { id: 'nav-retention', group: gNav, label: t('nav.retention'), icon: <Archive className="h-3.5 w-3.5" />, run: () => go('/retention') },
                { id: 'nav-recovery', group: gNav, label: t('bin.title'), icon: <ArchiveRestore className="h-3.5 w-3.5" />, run: () => go('/recycle-bin') },
                { id: 'nav-jobs', group: gNav, label: t('nav.jobs'), icon: <ListChecks className="h-3.5 w-3.5" />, run: () => go('/jobs') },
                { id: 'nav-mig', group: gNav, label: t('nav.migrations'), icon: <ArrowLeftRight className="h-3.5 w-3.5" />, run: () => go('/migrations') },
              ]
            : []),
          ...(canPlatform
            ? [{ id: 'nav-plat', group: gNav, label: t('nav.platform'), icon: <Sliders className="h-3.5 w-3.5" />, run: () => go('/platform') }]
            : []),
          { id: 'nav-access', group: gNav, label: t('nav.access'), icon: <KeyRound className="h-3.5 w-3.5" />, run: () => go('/access') },
          ...(canAudits
            ? [{ id: 'nav-audits', group: gNav, label: t('nav.audits'), icon: <FileClock className="h-3.5 w-3.5" />, run: () => go('/audits') }]
            : []),
          { id: 'nav-public', group: gNav, label: t('nav.publicBrowse'), icon: <Compass className="h-3.5 w-3.5" />, run: () => go('/public') },
        ]
      : [
          { id: 'nav-public', group: gNav, label: t('nav.publicBrowse'), icon: <Compass className="h-3.5 w-3.5" />, run: () => go('/public') },
          { id: 'nav-search', group: gNav, label: t('nav.search'), icon: <Search className="h-3.5 w-3.5" />, run: () => go('/search') },
          { id: 'nav-login', group: gNav, label: t('nav.signIn'), icon: <KeyRound className="h-3.5 w-3.5" />, run: () => go('/login') },
        ];

    const repos: CommandItem[] = (reposQuery.data?.items ?? [])
      .filter((r) => isAuth || r.anonymousRead)
      .map((r) => ({
        id: `repo-${r.id}`,
        group: gRepos,
        label: r.name,
        meta: `${r.format} · ${r.type}`,
        icon: <FormatIcon format={r.format} size="sm" />,
        run: () => go(isAuth ? `/repositories/${r.id}` : `/public/repositories/${r.id}`),
      }));

    const prefs: CommandItem[] = [
      {
        id: 'theme-light',
        group: gPrefs,
        label: t('theme.light'),
        icon: <Sun className="h-3.5 w-3.5" />,
        run: (trigger) => {
          const origin = resolveTransitionOrigin(trigger);
          onOpenChange(false);
          setMode('light', origin);
        },
      },
      {
        id: 'theme-dark',
        group: gPrefs,
        label: t('theme.dark'),
        icon: <Moon className="h-3.5 w-3.5" />,
        run: (trigger) => {
          const origin = resolveTransitionOrigin(trigger);
          onOpenChange(false);
          setMode('dark', origin);
        },
      },
      {
        id: 'lang-toggle',
        group: gPrefs,
        label: locale === 'zh-CN' ? 'Switch to English' : '切换为简体中文',
        icon: <Languages className="h-3.5 w-3.5" />,
        run: () => {
          toggleLocale();
          onOpenChange(false);
        },
      },
    ];

    const q = query.trim().toLowerCase();
    const matchedStatic = q
      ? [...nav, ...repos, ...prefs].filter(
          (it) =>
            it.label.toLowerCase().includes(q) ||
            (it.meta ?? '').toLowerCase().includes(q) ||
            it.group.toLowerCase().includes(q),
        )
      : [...nav, ...repos, ...prefs];

    const liveArtifacts: CommandItem[] =
      debouncedQuery.length >= 2
        ? [
            ...(artifactsSearchQuery.data?.items ?? []).map((a) => {
              const { name, version } = artifactLabel(a);
              return {
                id: `artifact-${a.assetId}`,
                group: gArts,
                label: name,
                meta: [version, a.repoName, a.format].filter(Boolean).join(' · '),
                icon: <FileCode2 className="h-3.5 w-3.5" />,
                run: () =>
                  go(repositoryResultHref(a, isAuth)),
              };
            }),
            {
              id: 'search-all-artifacts',
              group: gArts,
              label: t('cmdk.searchArtifacts', { query: query.trim() }),
              icon: <Search className="h-3.5 w-3.5" />,
              run: () => go(`/search?q=${encodeURIComponent(query.trim())}`),
            },
          ]
        : [];

    return [...matchedStatic, ...liveArtifacts];
  }, [
    artifactsSearchQuery.data,
    canAudits,
    canPlatform,
    debouncedQuery,
    isAdmin,
    isAuth,
    locale,
    navigate,
    onOpenChange,
    query,
    reposQuery.data,
    setMode,
    t,
    toggleLocale,
  ]);

  const grouped = useMemo(() => {
    const groups: { name: string; entries: { item: CommandItem; flatIdx: number }[] }[] = [];
    const byName = new Map<string, { name: string; entries: { item: CommandItem; flatIdx: number }[] }>();
    items.forEach((item, flatIdx) => {
      let bucket = byName.get(item.group);
      if (!bucket) {
        bucket = { name: item.group, entries: [] };
        byName.set(item.group, bucket);
        groups.push(bucket);
      }
      bucket.entries.push({ item, flatIdx });
    });
    return groups;
  }, [items]);

  useEffect(() => {
    setActiveIdx(0);
  }, [query, open]);

  useEffect(() => {
    if (!open) return;
    const el = listRef.current?.querySelector<HTMLElement>(`[data-cmd-idx="${activeIdx}"]`);
    el?.scrollIntoView({ block: 'nearest' });
  }, [activeIdx, open]);

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="lin-scrim fixed inset-0 z-50" />
        <Dialog.Content
          aria-label={t('cmdk.title')}
          className="lin-dialog lin-dialog-animate fixed top-[14%] left-1/2 z-50 w-[calc(100vw-2rem)] max-w-lg -translate-x-1/2 overflow-hidden rounded-xl"
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown') {
              e.preventDefault();
              setActiveIdx((i) => Math.min(i + 1, Math.max(0, items.length - 1)));
            } else if (e.key === 'ArrowUp') {
              e.preventDefault();
              setActiveIdx((i) => Math.max(i - 1, 0));
            } else if (e.key === 'Enter' && items[activeIdx]) {
              e.preventDefault();
              const activeEl = listRef.current?.querySelector<HTMLElement>(
                `[data-cmd-idx="${activeIdx}"]`,
              );
              items[activeIdx].run(activeEl ?? undefined);
            }
          }}
        >
          <Dialog.Title className="sr-only">{t('cmdk.title')}</Dialog.Title>
          <Dialog.Description className="sr-only">
            {t('cmdk.desc')} ({shortcutLabel})
          </Dialog.Description>
          <div
            className="flex h-12 items-center gap-2.5 border-b px-3.5"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <Search className="h-4 w-4 shrink-0" style={{ color: 'var(--text-muted)' }} />
            <input
              autoFocus
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t('cmdk.placeholder')}
              className="min-w-0 flex-1 bg-transparent text-sm outline-none placeholder:text-[var(--text-muted)]"
              style={{ color: 'var(--text-primary)' }}
            />
            <kbd className="lin-kbd">ESC</kbd>
          </div>

          <div ref={listRef} className="max-h-84 overflow-y-auto p-1.5">
            {items.length === 0 ? (
              <div className="py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('cmdk.empty')}
              </div>
            ) : (
              grouped.map((group) => (
                <div key={group.name} className="mb-1.5 last:mb-0">
                  <div
                    className="px-2.5 py-1 text-[10px] font-semibold uppercase tracking-wider"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    {group.name}
                  </div>
                  {group.entries.map(({ item, flatIdx }) => {
                    const selected = flatIdx === activeIdx;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        data-cmd-idx={flatIdx}
                        onMouseEnter={() => setActiveIdx(flatIdx)}
                        onClick={(e) => item.run(e)}
                        className="flex w-full cursor-pointer items-center justify-between gap-2 rounded-md px-2.5 py-2 text-left text-[13px] transition-colors"
                        style={{
                          backgroundColor: selected ? 'var(--accent-soft)' : 'transparent',
                          color: selected ? 'var(--accent-text)' : 'var(--text-primary)',
                        }}
                      >
                        <span className="flex min-w-0 items-center gap-2.5">
                          <span style={{ color: selected ? 'var(--accent)' : 'var(--text-muted)' }}>
                            {item.icon}
                          </span>
                          <span className="truncate font-medium">{item.label}</span>
                        </span>
                        <span className="flex shrink-0 items-center gap-2">
                          {item.meta && (
                            <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              {item.meta}
                            </span>
                          )}
                          {selected && <kbd className="lin-kbd">↵</kbd>}
                        </span>
                      </button>
                    );
                  })}
                </div>
              ))
            )}
          </div>

          <div
            className="flex items-center justify-between gap-3 border-t px-3.5 py-2 text-[11px]"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-muted)',
            }}
          >
            <div className="flex items-center gap-3">
              <span className="inline-flex items-center gap-1">
                <kbd className="lin-kbd">↑</kbd>
                <kbd className="lin-kbd">↓</kbd>
                <span>{t('cmdk.hintNavigate')}</span>
              </span>
              <span className="inline-flex items-center gap-1">
                <kbd className="lin-kbd">↵</kbd>
                <span>{t('cmdk.hintSelect')}</span>
              </span>
            </div>
            <span className="inline-flex items-center gap-1">
              <kbd className="lin-kbd">ESC</kbd>
              <span>{t('cmdk.hintClose')}</span>
            </span>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
