import { useState } from 'react';
import { Link, NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom';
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
  LayoutDashboard,
  ListChecks,
  LogIn,
  LogOut,
  Search,
  Sliders,
} from 'lucide-react';
import { getReadiness } from '../client/sdk.gen';
import { unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import { CommandPalette } from './CommandPalette';
import { Button, ThemeLangControls } from './ui/Button';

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

export function Layout() {
  const { principal, logout } = useAuth();
  const { t } = useI18n();
  const navigate = useNavigate();
  const location = useLocation();
  const [cmdOpen, setCmdOpen] = useState(false);

  const isAuthenticated = Boolean(principal?.authenticated);
  const isAdmin = isAuthenticated && principal?.role === 'admin';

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
        { to: '/search', label: t('nav.search'), icon: Search, end: false },
      ],
    },
    ...(isAdmin
      ? [
          {
            label: t('nav.groupOperations'),
            items: [
              { to: '/storage-pools', label: t('nav.storagePools'), icon: HardDrive, end: false },
              { to: '/jobs', label: t('nav.jobs'), icon: ListChecks, end: false },
              { to: '/migrations', label: t('nav.migrations'), icon: ArrowLeftRight, end: false },
            ],
          },
        ]
      : []),
    {
      label: t('nav.groupGovernance'),
      items: [
        ...(isAdmin ? [{ to: '/platform', label: t('nav.platform'), icon: Sliders, end: false }] : []),
        { to: '/access', label: t('nav.access'), icon: KeyRound, end: false },
        ...(isAdmin ? [{ to: '/audits', label: t('nav.audits'), icon: FileClock, end: false }] : []),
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

  // Derive top-bar contextual breadcrumb from current route
  const breadcrumb = (() => {
    const p = location.pathname;
    if (p === '/') return { section: t('nav.groupWorkspace'), title: t('nav.overview') };
    if (p.startsWith('/repositories/')) return { section: t('nav.groupWorkspace'), title: t('nav.repositories'), sub: t('repoDetail.tabAssets') };
    if (p.startsWith('/repositories')) return { section: t('nav.groupWorkspace'), title: t('nav.repositories') };
    if (p.startsWith('/search')) return { section: t('nav.groupWorkspace'), title: t('nav.search') };
    if (p.startsWith('/storage-pools')) return { section: t('nav.groupOperations'), title: t('nav.storagePools') };
    if (p.startsWith('/jobs')) return { section: t('nav.groupOperations'), title: t('nav.jobs') };
    if (p.startsWith('/migrations')) return { section: t('nav.groupOperations'), title: t('nav.migrations') };
    if (p.startsWith('/platform')) return { section: t('nav.groupGovernance'), title: t('nav.platform') };
    if (p.startsWith('/access')) return { section: t('nav.groupGovernance'), title: t('nav.access') };
    if (p.startsWith('/audits')) return { section: t('nav.groupGovernance'), title: t('nav.audits') };
    if (p.startsWith('/public')) return { section: t('nav.groupWorkspace'), title: t('nav.publicBrowse') };
    return { section: 'Arka', title: '' };
  })();

  const versionLabel = readyQuery.data?.version ? `v${readyQuery.data.version}` : 'v0.5';
  const isReady = readyQuery.data?.status === 'ready';

  return (
    <div className="flex h-dvh w-screen overflow-hidden" style={{ backgroundColor: 'var(--bg-app)' }}>
      {/* Linear-inspired quiet sidebar */}
      <aside className="flex min-h-0 w-56 shrink-0 flex-col overflow-hidden px-2.5 py-3 select-none">
        <div className="mb-3 flex items-center justify-between px-2">
          <Link to={isAuthenticated ? '/' : '/public'} className="flex items-center gap-2">
            <span
              className="flex h-6 w-6 items-center justify-center rounded-md text-white"
              style={{ backgroundColor: 'var(--accent)' }}
            >
              <svg viewBox="0 0 24 24" className="h-3.5 w-3.5" fill="none" stroke="currentColor" strokeWidth="2.3">
                <path d="M12 2L3 7v10l9 5 9-5V7l-9-5z" strokeLinejoin="round" />
                <path d="M12 22V12M3 7l9 5 9-5" strokeLinejoin="round" />
              </svg>
            </span>
            <span className="text-[14px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
              Arka
            </span>
          </Link>
          <span
            className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
            style={{
              borderColor: 'var(--border-subtle)',
              backgroundColor: 'var(--bg-surface)',
              color: 'var(--text-muted)',
            }}
          >
            {versionLabel}
          </span>
        </div>

        {/* ⌘K Command Palette Trigger */}
        <button
          type="button"
          onClick={() => setCmdOpen(true)}
          className="mb-3 flex h-7.5 w-full cursor-pointer items-center justify-between rounded-md border px-2.5 text-xs transition-colors hover:bg-[var(--bg-hover)]"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-muted)',
          }}
        >
          <span className="flex items-center gap-1.5 truncate">
            <Search className="h-3.5 w-3.5 shrink-0" />
            <span className="truncate">{t('common.search').replace('...', '')}</span>
          </span>
          <kbd className="lin-kbd">⌘K</kbd>
        </button>

        {/* Grouped monochromatic navigation */}
        <nav className="min-h-0 flex-1 space-y-4 overflow-y-auto pr-0.5">
          {navGroups.map((group) => (
            <div key={group.label}>
              <div
                className="mb-1 px-2 text-[10px] font-semibold uppercase tracking-wider"
                style={{ color: 'var(--text-muted)' }}
              >
                {group.label}
              </div>
              <div className="space-y-0.5">
                {group.items.map((item) => {
                  const Icon = item.icon;
                  return (
                    <NavLink
                      key={item.to}
                      to={item.to}
                      end={item.end}
                      className="flex h-7.5 items-center gap-2 rounded-md px-2 text-[13px] font-medium transition-colors hover:bg-[var(--bg-hover)]"
                      style={({ isActive }) => ({
                        backgroundColor: isActive ? 'var(--bg-active)' : undefined,
                        color: isActive ? 'var(--text-primary)' : 'var(--text-secondary)',
                      })}
                    >
                      {({ isActive }) => (
                        <>
                          <Icon
                            className="h-3.5 w-3.5 shrink-0"
                            style={{ color: isActive ? 'var(--accent)' : 'var(--text-muted)' }}
                          />
                          <span className="truncate">{item.label}</span>
                        </>
                      )}
                    </NavLink>
                  );
                })}
              </div>
            </div>
          ))}
        </nav>

        {/* Quiet footer links + account */}
        <div
          className="mt-3 space-y-0.5 border-t pt-2.5"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          {isAuthenticated && (
            <NavLink
              to="/public"
              className="flex h-7 items-center gap-2 rounded-md px-2 text-xs transition-colors hover:bg-[var(--bg-hover)]"
              style={({ isActive }) => ({
                backgroundColor: isActive ? 'var(--bg-active)' : undefined,
                color: isActive ? 'var(--text-primary)' : 'var(--text-muted)',
              })}
            >
              <Compass className="h-3.5 w-3.5 shrink-0" />
              <span className="truncate">{t('nav.publicBrowse')}</span>
            </NavLink>
          )}
          <a
            href="/api/v1/docs"
            target="_blank"
            rel="noreferrer"
            className="flex h-7 items-center gap-2 rounded-md px-2 text-xs transition-colors hover:bg-[var(--bg-hover)]"
            style={{ color: 'var(--text-muted)' }}
          >
            <BookOpen className="h-3.5 w-3.5 shrink-0" />
            <span className="truncate">{t('nav.apiDocs')}</span>
          </a>

          {isAuthenticated ? (
            <div
              className="mt-1.5 flex items-center justify-between rounded-md border px-2 py-1.5"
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
                >
                  {(principal?.username ?? 'A').slice(0, 1)}
                </span>
                <div className="min-w-0">
                  <div className="truncate text-xs font-medium leading-tight" style={{ color: 'var(--text-primary)' }}>
                    {principal?.username}
                  </div>
                  <div className="truncate text-[10px] leading-tight" style={{ color: 'var(--text-muted)' }}>
                    {principal?.role === 'admin' ? t('access.roleAdmin') : t('access.roleMember')}
                  </div>
                </div>
              </div>
              <button
                type="button"
                onClick={() => {
                  logout();
                  navigate('/public');
                }}
                title={t('nav.signOut')}
                className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--bg-hover)]"
                style={{ color: 'var(--text-muted)' }}
              >
                <LogOut className="h-3.5 w-3.5" />
              </button>
            </div>
          ) : (
            <div className="pt-1.5">
              <Button size="sm" variant="primary" className="w-full" onClick={() => navigate('/login')}>
                <LogIn className="h-3.5 w-3.5" />
                {t('nav.signIn')}
              </Button>
            </div>
          )}
        </div>
      </aside>

      {/* Full-bleed inset workspace canvas */}
      <div className="flex min-h-0 min-w-0 flex-1 p-2 pl-0">
        <div
          className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-lg border"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-subtle)',
            boxShadow: 'var(--shadow-canvas)',
          }}
        >
          {/* Contextual top bar */}
          <header
            className="flex h-10 shrink-0 items-center justify-between border-b px-5"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <div className="flex min-w-0 items-center gap-1.5 text-xs">
              {!isAuthenticated ? (
                <span className="inline-flex items-center gap-1.5 font-medium" style={{ color: 'var(--text-secondary)' }}>
                  <span className="h-1.5 w-1.5 rounded-full bg-sky-500" />
                  {t('nav.guest')}
                </span>
              ) : (
                <>
                  <span style={{ color: 'var(--text-muted)' }}>{breadcrumb.section}</span>
                  {breadcrumb.title && (
                    <>
                      <ChevronRight className="h-3 w-3 shrink-0" style={{ color: 'var(--text-muted)' }} />
                      <span className="truncate font-medium" style={{ color: 'var(--text-primary)' }}>
                        {breadcrumb.title}
                      </span>
                    </>
                  )}
                </>
              )}
            </div>

            <div className="flex items-center gap-2">
              {isAuthenticated && readyQuery.data && (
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
                    style={{ backgroundColor: isReady ? '#10b981' : '#f43f5e' }}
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
            <Outlet />
          </main>
        </div>
      </div>

      <CommandPalette open={cmdOpen} onOpenChange={setCmdOpen} />
    </div>
  );
}
