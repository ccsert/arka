import { Suspense, lazy, useEffect, useState } from 'react';
import { Link, NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import { useQuery } from '@tanstack/react-query';
import {
  ArrowLeftRight,
  BookOpen,
  ChevronRight,
  Compass,
  Database,
  FileClock,
  HardDrive,
  KeyRound,
  Layers,
  LayoutDashboard,
  ListChecks,
  ScanSearch,
  Archive,
  ArchiveRestore,
  LogOut,
  Menu,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  Sliders,
  X,
} from 'lucide-react';
import { getHealth, getReadiness } from '../client/sdk.gen';
import { unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useBranding } from '../lib/branding';
import { formatRegistryVersion } from '../lib/buildVersion';
import {
  canAccessAuditsPage,
  canAccessPlatformPage,
  isPlatformAdmin,
} from '../lib/m2Payloads';
import { BreadcrumbProvider, useBreadcrumbContext } from '../lib/breadcrumb';
import { getCommandShortcutLabel } from '../lib/hooks';
import { useI18n } from '../lib/i18n';
import { BrandLogo } from './ui/BrandLogo';
import { Button, ThemeLangControls } from './ui/Button';
import { RouteFallback } from './ui/RouteFallback';

const CommandPalette = lazy(() =>
  import('./CommandPalette').then((m) => ({ default: m.CommandPalette })),
);

const SIDEBAR_STORAGE_KEY = 'arka_sidebar_collapsed';

interface NavEntry {
  to: string;
  label: string;
  icon: typeof LayoutDashboard;
  end: boolean;
}

interface NavGroup {
  label: string;
  items: NavEntry[];
}

interface CrumbSegment {
  label: string;
  to?: string;
}

export function Layout() {
  return (
    <BreadcrumbProvider>
      <LayoutShell />
    </BreadcrumbProvider>
  );
}

function LayoutShell() {
  const { principal, logout } = useAuth();
  const { branding } = useBranding();
  const { t } = useI18n();
  const { detailLabel } = useBreadcrumbContext();
  const navigate = useNavigate();
  const location = useLocation();
  const [cmdOpen, setCmdOpen] = useState(false);
  const [cmdMounted, setCmdMounted] = useState(false);
  const [drawerOpen, setDrawerOpen] = useState(false);

  const openCommandPalette = (next: boolean) => {
    if (next) setCmdMounted(true);
    setCmdOpen(next);
  };

  // Mount lazy CommandPalette on first Cmd/Ctrl+K press; once mounted, CommandPalette handles toggles itself.
  useEffect(() => {
    if (cmdMounted) return;
    const onCmdK = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setCmdMounted(true);
        setCmdOpen(true);
      }
    };
    window.addEventListener('keydown', onCmdK);
    return () => window.removeEventListener('keydown', onCmdK);
  }, [cmdMounted]);
  const [collapsed, setCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem(SIDEBAR_STORAGE_KEY) === '1';
    } catch {
      return false;
    }
  });

  const isAuthenticated = Boolean(principal?.authenticated);
  const isAdmin = isPlatformAdmin(principal);
  const canPlatform = canAccessPlatformPage(principal);
  const canAudits = canAccessAuditsPage(principal);
  const delegatedCapCount = !isAdmin ? (principal?.capabilities?.length ?? 0) : 0;
  const shortcutLabel = getCommandShortcutLabel();

  const toggleCollapsed = () => {
    setCollapsed((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(SIDEBAR_STORAGE_KEY, next ? '1' : '0');
      } catch {
        // Ignore storage errors
      }
      return next;
    });
  };

  // Close mobile drawer when route changes
  useEffect(() => {
    setDrawerOpen(false);
  }, [location.pathname]);

  // Keyboard shortcut `[` to toggle desktop sidebar
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== '[' || e.metaKey || e.ctrlKey || e.altKey) return;
      const target = e.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.tagName === 'SELECT' ||
          target.isContentEditable)
      ) {
        return;
      }
      e.preventDefault();
      toggleCollapsed();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const healthQuery = useQuery({
    queryKey: ['health'],
    staleTime: 60_000,
    retry: false,
    queryFn: async () => unwrap(await getHealth()),
  });

  const readyQuery = useQuery({
    queryKey: ['ready'],
    enabled: isAuthenticated,
    staleTime: 30_000,
    retry: false,
    queryFn: async () => unwrap(await getReadiness()),
  });

  const authGroups: NavGroup[] = [
    {
      label: t('nav.groupWorkspace'),
      items: [
        { to: '/', label: t('nav.overview'), icon: LayoutDashboard, end: true },
        { to: '/repositories', label: t('nav.repositories'), icon: Database, end: false },
        { to: '/builds', label: t('nav.builds'), icon: Layers, end: false },
        { to: '/search', label: t('nav.search'), icon: Search, end: false },
      ],
    },
    ...(isAdmin
      ? [
          {
            label: t('nav.groupOperations'),
            items: [
              { to: '/storage-pools', label: t('nav.storagePools'), icon: HardDrive, end: false },
              { to: '/retention', label: t('nav.retention'), icon: Archive, end: false },
              { to: '/recycle-bin', label: t('bin.title'), icon: ArchiveRestore, end: false },
              { to: '/jobs', label: t('nav.jobs'), icon: ListChecks, end: false },
              { to: '/migrations', label: t('nav.migrations'), icon: ArrowLeftRight, end: false },
            ],
          },
        ]
      : []),
    {
      label: t('nav.groupGovernance'),
      items: [
        ...(isAdmin ? [{ to: '/asset-review', label: t('nav.assetReview'), icon: ScanSearch, end: false }] : []),
        ...(canPlatform ? [{ to: '/platform', label: t('nav.platform'), icon: Sliders, end: false }] : []),
        { to: '/access', label: t('nav.access'), icon: KeyRound, end: false },
        ...(canAudits ? [{ to: '/audits', label: t('nav.audits'), icon: FileClock, end: false }] : []),
      ],
    },
  ];

  const guestGroups: NavGroup[] = [
    {
      label: t('nav.groupWorkspace'),
      items: [
        { to: '/public', label: t('nav.publicBrowse'), icon: Compass, end: false },
        { to: '/search', label: t('nav.search'), icon: Search, end: false },
      ],
    },
  ];

  const navGroups = isAuthenticated ? authGroups : guestGroups;

  const crumbs = ((): CrumbSegment[] => {
    const p = location.pathname;
    if (!isAuthenticated) {
      if (p.startsWith('/public/repositories/')) {
        return [
          { label: t('nav.publicBrowse'), to: '/public' },
          ...(detailLabel ? [{ label: detailLabel }] : []),
        ];
      }
      if (p.startsWith('/search')) {
        return [{ label: t('nav.publicBrowse'), to: '/public' }, { label: t('nav.search') }];
      }
      return [{ label: t('nav.publicBrowse') }];
    }
    if (p === '/') return [{ label: t('nav.groupWorkspace'), to: '/' }, { label: t('nav.overview') }];
    if (p.startsWith('/repositories/')) {
      return [
        { label: t('nav.groupWorkspace'), to: '/' },
        { label: t('nav.repositories'), to: '/repositories' },
        ...(detailLabel ? [{ label: detailLabel }] : []),
      ];
    }
    if (p.startsWith('/repositories')) return [{ label: t('nav.groupWorkspace'), to: '/' }, { label: t('nav.repositories') }];
    if (p.startsWith('/builds')) return [{ label: t('nav.groupWorkspace'), to: '/' }, { label: t('nav.builds') }];
    if (p.startsWith('/search')) return [{ label: t('nav.groupWorkspace'), to: '/' }, { label: t('nav.search') }];
    if (p.startsWith('/storage-pools')) return [{ label: t('nav.groupOperations') }, { label: t('nav.storagePools') }];
    if (p.startsWith('/asset-review')) return [{ label: t('nav.groupGovernance') }, { label: t('nav.assetReview') }];
    if (p.startsWith('/retention')) return [{ label: t('nav.groupOperations') }, { label: t('nav.retention') }];
    if (p.startsWith('/recycle-bin')) return [{ label: t('nav.groupOperations') }, { label: t('bin.title') }];
    if (p.startsWith('/jobs')) return [{ label: t('nav.groupOperations') }, { label: t('nav.jobs') }];
    if (p.startsWith('/migrations')) return [{ label: t('nav.groupOperations') }, { label: t('nav.migrations') }];
    if (p.startsWith('/platform')) return [{ label: t('nav.groupGovernance') }, { label: t('nav.platform') }];
    if (p.startsWith('/access')) return [{ label: t('nav.groupGovernance') }, { label: t('nav.access') }];
    if (p.startsWith('/audits')) return [{ label: t('nav.groupGovernance') }, { label: t('nav.audits') }];
    if (p.startsWith('/public/repositories/')) {
      return [
        { label: t('nav.publicBrowse'), to: '/public' },
        ...(detailLabel ? [{ label: detailLabel }] : []),
      ];
    }
    if (p.startsWith('/public')) return [{ label: t('nav.groupWorkspace'), to: '/' }, { label: t('nav.publicBrowse') }];
    return [{ label: branding.siteName }];
  })();

  const versionLabel = formatRegistryVersion(healthQuery.data?.version);
  const isReady = readyQuery.data?.status === 'ready';

  const renderSidebarContent = (compact: boolean) => (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden select-none">
      {/* Brand header */}
      <div className={`mb-3 flex items-center ${compact ? 'justify-center px-0' : 'justify-between px-2'}`}>
        <Link to={isAuthenticated ? '/' : '/public'} className="flex min-w-0 items-center gap-2">
          <BrandLogo size={24} className="shrink-0" />
          {!compact && (
            <span className="flex min-w-0 flex-col">
              <span title={branding.siteName} className="truncate text-sm font-semibold tracking-tight">{branding.siteName}</span>
              <span data-testid="registry-version" title={versionLabel} className="truncate font-mono text-[10px] text-[var(--text-muted)]">
                {versionLabel}
              </span>
            </span>
          )}
        </Link>
      </div>

      {/* Command Palette Trigger */}
      <button
        type="button"
        onClick={() => {
          setDrawerOpen(false);
          openCommandPalette(true);
        }}
        title={`${t('common.search').replace('...', '')} (${shortcutLabel})`}
        aria-label={t('common.search').replace('...', '')}
        className={`mb-3 flex h-8 w-full cursor-pointer items-center rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-xs text-[var(--text-muted)] transition-[background-color,border-color,color] duration-120 hover:border-[var(--border-strong)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-secondary)] ${
          compact ? 'justify-center px-0' : 'justify-between px-2.5'
        }`}
        style={{ boxShadow: 'var(--shadow-btn-secondary)' }}
      >
        <span className="flex items-center gap-1.5 truncate">
          <Search className="h-3.5 w-3.5 shrink-0" />
          {!compact && <span className="truncate">{t('common.search').replace('...', '')}</span>}
        </span>
        {!compact && <kbd className="lin-kbd">{shortcutLabel}</kbd>}
      </button>

      {/* Grouped Navigation */}
      <nav className="min-h-0 flex-1 space-y-4 overflow-y-auto pr-0.5">
        {navGroups.map((group) => (
          <div key={group.label}>
            {!compact && (
              <div
                className="mb-1 px-2.5 text-[11px] font-semibold uppercase tracking-wider"
                style={{ color: 'var(--text-muted)' }}
              >
                {group.label}
              </div>
            )}
            <div className="space-y-0.5">
              {group.items.map((item) => {
                const Icon = item.icon;
                return (
                  <NavLink
                    key={item.to}
                    to={item.to}
                    end={item.end}
                    title={compact ? item.label : undefined}
                    aria-label={item.label}
                    className={`group relative flex h-8 items-center rounded-md text-[13px] font-medium transition-colors hover:bg-[var(--bg-hover)] ${
                      compact ? 'justify-center px-0' : 'gap-2.5 px-2.5'
                    }`}
                    style={({ isActive }) => ({
                      backgroundColor: isActive ? 'var(--accent-soft)' : undefined,
                      color: isActive ? 'var(--accent-text)' : 'var(--text-secondary)',
                    })}
                  >
                    {({ isActive }) => (
                      <>
                        {isActive && !compact && (
                          <span
                            aria-hidden="true"
                            className="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-full"
                            style={{ backgroundColor: 'var(--accent)' }}
                          />
                        )}
                        <Icon
                          className="h-3.5 w-3.5 shrink-0 transition-colors"
                          style={{ color: isActive ? 'var(--accent)' : 'var(--text-muted)' }}
                        />
                        {!compact && <span className="truncate">{item.label}</span>}
                      </>
                    )}
                  </NavLink>
                );
              })}
            </div>
          </div>
        ))}
      </nav>

      {/* Footer links & account */}
      <div
        className="mt-3 space-y-0.5 border-t pt-2.5"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        {isAuthenticated && (
          <NavLink
            to="/public"
            title={compact ? t('nav.publicBrowse') : undefined}
            aria-label={t('nav.publicBrowse')}
            className={`flex h-7 items-center rounded-md text-xs transition-colors hover:bg-[var(--bg-hover)] ${
              compact ? 'justify-center px-0' : 'gap-2.5 px-2.5'
            }`}
            style={({ isActive }) => ({
              backgroundColor: isActive ? 'var(--accent-soft)' : undefined,
              color: isActive ? 'var(--accent-text)' : 'var(--text-muted)',
            })}
          >
            <Compass className="h-3.5 w-3.5 shrink-0" />
            {!compact && <span className="truncate">{t('nav.publicBrowse')}</span>}
          </NavLink>
        )}
        <a
          href="/api/v1/docs"
          target="_blank"
          rel="noreferrer"
          title={compact ? t('nav.apiDocs') : undefined}
          aria-label={t('nav.apiDocs')}
          className={`flex h-7 items-center rounded-md text-xs transition-colors hover:bg-[var(--bg-hover)] ${
            compact ? 'justify-center px-0' : 'gap-2.5 px-2.5'
          }`}
          style={{ color: 'var(--text-muted)' }}
        >
          <BookOpen className="h-3.5 w-3.5 shrink-0" />
          {!compact && <span className="truncate">{t('nav.apiDocs')}</span>}
        </a>

        {isAuthenticated && (
          <div
            className={`mt-1.5 flex items-center rounded-md border py-1.5 ${
              compact ? 'flex-col gap-1.5 px-1' : 'justify-between px-2'
            }`}
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-subtle)',
            }}
          >
            <div className="flex min-w-0 items-center gap-2">
              <span
                className="flex h-5.5 w-5.5 shrink-0 items-center justify-center rounded-full text-[10px] font-semibold uppercase"
                style={{
                  backgroundColor: 'var(--accent-soft)',
                  color: 'var(--accent-text)',
                }}
                title={principal?.username}
              >
                {(principal?.username ?? 'A').slice(0, 1)}
              </span>
              {!compact && (
                <div className="min-w-0">
                  <div className="truncate text-xs font-medium leading-tight" style={{ color: 'var(--text-primary)' }}>
                    {principal?.username}
                  </div>
                  <div
                    className="truncate text-[10px] leading-tight"
                    style={{ color: 'var(--text-muted)' }}
                    title={
                      delegatedCapCount > 0
                        ? (principal?.capabilities ?? []).join(', ')
                        : undefined
                    }
                  >
                    {principal?.role === 'admin'
                      ? t('access.roleAdmin')
                      : delegatedCapCount > 0
                        ? `${t('access.roleMember')} · ${t('nav.delegatedCaps', { count: delegatedCapCount })}`
                        : t('access.roleMember')}
                  </div>
                </div>
              )}
            </div>
            <button
              type="button"
              onClick={() => {
                logout();
                navigate('/public');
              }}
              title={t('nav.signOut')}
              aria-label={t('nav.signOut')}
              className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--bg-hover)]"
              style={{ color: 'var(--text-muted)' }}
            >
              <LogOut className="h-3.5 w-3.5" />
            </button>
          </div>
        )}
      </div>
    </div>
  );

  return (
    <div className="flex h-dvh w-screen overflow-hidden" style={{ backgroundColor: 'var(--bg-app)' }}>
      {/* Desktop Collapsible Sidebar (hidden below 1024px) */}
      <aside
        className={`hidden min-h-0 shrink-0 flex-col overflow-hidden py-3 transition-[width] duration-150 lg:flex ${
          collapsed ? 'w-14 px-1.5' : 'w-56 px-2.5'
        }`}
      >
        {renderSidebarContent(collapsed)}
      </aside>

      {/* Mobile / Tablet Navigation Drawer (<1024px) */}
      <Dialog.Root open={drawerOpen} onOpenChange={setDrawerOpen}>
        <Dialog.Portal>
          <Dialog.Overlay className="lin-scrim fixed inset-0 z-40 lg:hidden" />
          <Dialog.Content
            className="lin-drawer-animate fixed inset-y-0 left-0 z-50 flex w-64 flex-col border-r px-3 py-3 outline-none lg:hidden"
            style={{
              backgroundColor: 'var(--bg-app)',
              borderColor: 'var(--border-subtle)',
              boxShadow: 'var(--shadow-dialog)',
            }}
          >
            <Dialog.Title className="sr-only">{t('nav.drawerTitle')}</Dialog.Title>
            <Dialog.Description className="sr-only">{t('nav.drawerDesc')}</Dialog.Description>
            <div className="mb-1 flex justify-end">
              <Dialog.Close
                aria-label={t('common.close')}
                title={t('common.close')}
                className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
                style={{ color: 'var(--text-muted)' }}
              >
                <X className="h-4 w-4" />
              </Dialog.Close>
            </div>
            {renderSidebarContent(false)}
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>

      {/* Full-bleed inset workspace canvas */}
      <div className="flex min-h-0 min-w-0 flex-1 lg:p-2 lg:pl-0">
        <div
          className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden lg:rounded-xl lg:border"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-subtle)',
            boxShadow: 'var(--shadow-canvas)',
          }}
        >
          {/* Contextual top bar */}
          <header
            className="flex h-11 shrink-0 items-center justify-between gap-2 border-b px-3 lg:px-5"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <div className="flex min-w-0 items-center gap-1.5 text-xs">
              {/* Mobile drawer button */}
              <button
                type="button"
                onClick={() => setDrawerOpen(true)}
                aria-label={t('nav.openMenu')}
                title={t('nav.openMenu')}
                className="inline-flex h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-md transition-colors hover:bg-[var(--bg-hover)] lg:hidden"
                style={{ color: 'var(--text-secondary)' }}
              >
                <Menu className="h-4 w-4" />
              </button>

              {/* Desktop sidebar collapse toggle */}
              <button
                type="button"
                onClick={toggleCollapsed}
                aria-label={collapsed ? t('nav.expandSidebar') : t('nav.collapseSidebar')}
                title={collapsed ? t('nav.expandSidebar') : t('nav.collapseSidebar')}
                className="hidden h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-md transition-colors hover:bg-[var(--bg-hover)] lg:inline-flex"
                style={{ color: 'var(--text-muted)' }}
              >
                {collapsed ? (
                  <PanelLeftOpen className="h-3.5 w-3.5" />
                ) : (
                  <PanelLeftClose className="h-3.5 w-3.5" />
                )}
              </button>

              {/* Clickable Breadcrumbs */}
              <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-1">
                {!isAuthenticated && (
                  <span
                    className="mr-1 hidden items-center gap-1.5 rounded border px-1.5 py-0.5 text-[10px] font-medium sm:inline-flex"
                    style={{
                      backgroundColor: 'var(--status-info-bg)',
                      borderColor: 'var(--status-info-border)',
                      color: 'var(--status-info-text)',
                    }}
                  >
                    <span
                      className="h-1.5 w-1.5 rounded-full"
                      style={{ backgroundColor: 'var(--status-info-base)' }}
                    />
                    {t('nav.guest')}
                  </span>
                )}
                {crumbs.map((seg, idx) => {
                  const isLast = idx === crumbs.length - 1;
                  return (
                    <span key={`${seg.label}-${idx}`} className="flex min-w-0 items-center gap-1">
                      {idx > 0 && (
                        <ChevronRight className="h-3 w-3 shrink-0" style={{ color: 'var(--text-muted)' }} />
                      )}
                      {seg.to && !isLast ? (
                        <Link
                          to={seg.to}
                          className="truncate transition-colors hover:underline"
                          style={{ color: 'var(--text-muted)' }}
                        >
                          {seg.label}
                        </Link>
                      ) : (
                        <span
                          className={`truncate ${isLast ? 'font-medium' : ''}`}
                          style={{ color: isLast ? 'var(--text-primary)' : 'var(--text-muted)' }}
                        >
                          {seg.label}
                        </span>
                      )}
                    </span>
                  );
                })}
              </nav>
            </div>

            <div className="flex shrink-0 items-center gap-2">
              {isAuthenticated && readyQuery.data && isAdmin && (
                <Link
                  to="/platform"
                  className="hidden items-center gap-1.5 rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors hover:bg-[var(--bg-hover)] sm:inline-flex"
                  style={{
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-secondary)',
                  }}
                >
                  <span
                    className="h-1.5 w-1.5 rounded-full"
                    style={{
                      backgroundColor: isReady
                        ? 'var(--status-success-base)'
                        : 'var(--status-danger-base)',
                    }}
                  />
                  <span>{isReady ? t('platform.readinessReady') : t('platform.readinessNotReady')}</span>
                </Link>
              )}
              <ThemeLangControls />
              {!isAuthenticated && (
                <Button size="sm" variant="primary" onClick={() => navigate('/login')}>
                  {t('nav.signIn')}
                </Button>
              )}
            </div>
          </header>

          <main className="min-h-0 flex-1 overflow-y-auto">
            <Suspense fallback={<RouteFallback />}>
              <Outlet />
            </Suspense>
          </main>
        </div>
      </div>

      {cmdMounted && (
        <Suspense fallback={null}>
          <CommandPalette open={cmdOpen} onOpenChange={openCommandPalette} />
        </Suspense>
      )}
    </div>
  );
}
