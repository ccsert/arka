import { useState } from 'react';
import { Link, NavLink, Outlet, useNavigate } from 'react-router-dom';
import {
  ArrowLeftRight,
  BookOpen,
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
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import { CommandPalette } from './CommandPalette';
import { Button, ThemeLangControls } from './ui/Button';

export function Layout() {
  const { principal, logout } = useAuth();
  const { t } = useI18n();
  const navigate = useNavigate();
  const [cmdOpen, setCmdOpen] = useState(false);

  const isAuthenticated = Boolean(principal?.authenticated);

  const authNav = [
    { to: '/', label: t('nav.overview'), icon: LayoutDashboard, end: true },
    { to: '/repositories', label: t('nav.repositories'), icon: Database, end: false },
    { to: '/storage-pools', label: t('nav.storagePools'), icon: HardDrive, end: false },
    { to: '/jobs', label: t('nav.jobs'), icon: ListChecks, end: false },
    { to: '/migrations', label: t('nav.migrations'), icon: ArrowLeftRight, end: false },
    { to: '/platform', label: t('nav.platform'), icon: Sliders, end: false },
    { to: '/access', label: t('nav.access'), icon: KeyRound, end: false },
    { to: '/audits', label: t('nav.audits'), icon: FileClock, end: false },
    { to: '/public', label: t('nav.publicBrowse'), icon: Compass, end: false },
  ];

  const guestNav = [
    { to: '/public', label: t('nav.publicBrowse'), icon: Compass, end: false },
  ];

  const navItems = isAuthenticated ? authNav : guestNav;

  return (
    <div className="flex h-screen overflow-hidden" style={{ backgroundColor: 'var(--bg-app)' }}>
      {/* Linear-style restrained sidebar */}
      <aside className="flex w-56 shrink-0 flex-col px-2.5 py-3 select-none">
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
          <span className="font-mono text-[10px]" style={{ color: 'var(--text-muted)' }}>
            v1
          </span>
        </div>

        {/* ⌘K Search trigger */}
        <button
          type="button"
          onClick={() => setCmdOpen(true)}
          className="mb-3 flex h-7 w-full cursor-pointer items-center justify-between rounded-md border px-2 text-xs transition-colors hover:bg-[var(--bg-hover)]"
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

        {/* Monochromatic neutral navigation */}
        <nav className="flex-1 space-y-0.5">
          {navItems.map((item) => {
            const Icon = item.icon;
            return (
              <NavLink
                key={item.to}
                to={item.to}
                end={item.end}
                className="flex h-7.5 items-center gap-2 rounded-md px-2 text-[13px] font-medium transition-colors"
                style={({ isActive }) => ({
                  backgroundColor: isActive ? 'var(--bg-active)' : 'transparent',
                  color: isActive ? 'var(--text-primary)' : 'var(--text-secondary)',
                })}
              >
                {({ isActive }) => (
                  <>
                    <Icon
                      className="h-3.5 w-3.5 shrink-0"
                      style={{ color: isActive ? 'var(--text-primary)' : 'var(--text-muted)' }}
                    />
                    <span className="truncate">{item.label}</span>
                  </>
                )}
              </NavLink>
            );
          })}
        </nav>

        <div
          className="mt-3 space-y-1 border-t pt-2.5"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <a
            href="/api/v1/docs"
            target="_blank"
            rel="noreferrer"
            className="flex h-7 items-center gap-2 rounded-md px-2 text-xs transition-colors hover:bg-[var(--bg-hover)]"
            style={{ color: 'var(--text-muted)' }}
          >
            <BookOpen className="h-3.5 w-3.5" />
            <span>{t('nav.apiDocs')}</span>
          </a>

          {isAuthenticated ? (
            <div className="flex items-center justify-between rounded-md px-2 py-1.5">
              <div className="flex min-w-0 items-center gap-2">
                <span
                  className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full text-[10px] font-semibold uppercase"
                  style={{
                    backgroundColor: 'var(--bg-active)',
                    color: 'var(--text-primary)',
                  }}
                >
                  {(principal?.username ?? 'A').slice(0, 1)}
                </span>
                <span
                  className="truncate text-xs font-medium"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  {principal?.username}
                </span>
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
            <Button size="sm" variant="primary" className="w-full" onClick={() => navigate('/login')}>
              <LogIn className="h-3.5 w-3.5" />
              {t('nav.signIn')}
            </Button>
          )}
        </div>
      </aside>

      {/* Main full-bleed inset workspace canvas (Linear desktop feel) */}
      <div className="flex min-w-0 flex-1 p-2 pl-0">
        <div
          className="flex min-w-0 flex-1 flex-col overflow-hidden rounded-lg border"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-subtle)',
          }}
        >
          <header
            className="flex h-11 shrink-0 items-center justify-between border-b px-5"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <div className="flex items-center gap-2 text-xs" style={{ color: 'var(--text-muted)' }}>
              {!isAuthenticated && (
                <span className="inline-flex items-center gap-1.5 font-medium" style={{ color: 'var(--text-secondary)' }}>
                  <span className="h-1.5 w-1.5 rounded-full bg-sky-500" />
                  {t('nav.guest')}
                </span>
              )}
            </div>

            <div className="flex items-center gap-2">
              <ThemeLangControls />
              {!isAuthenticated && (
                <Button size="sm" variant="primary" onClick={() => navigate('/login')}>
                  {t('nav.signIn')}
                </Button>
              )}
            </div>
          </header>

          <main className="flex-1 overflow-y-auto">
            <Outlet />
          </main>
        </div>
      </div>

      <CommandPalette open={cmdOpen} onOpenChange={setCmdOpen} />
    </div>
  );
}
