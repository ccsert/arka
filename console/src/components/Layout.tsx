import { Link, NavLink, Outlet, useNavigate } from 'react-router-dom';
import {
  ArrowLeftRight,
  BookOpen,
  Compass,
  Database,
  FileClock,
  KeyRound,
  LayoutDashboard,
  LogIn,
  LogOut,
  Sliders,
} from 'lucide-react';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import { Button, ThemeLangControls } from './ui/Button';

export function Layout() {
  const { principal, logout } = useAuth();
  const { t } = useI18n();
  const navigate = useNavigate();

  const isAuthenticated = Boolean(principal?.authenticated);

  const authNav = [
    { to: '/', label: t('nav.overview'), icon: LayoutDashboard, color: '#2563eb', end: true },
    { to: '/repositories', label: t('nav.repositories'), icon: Database, color: '#059669', end: false },
    { to: '/migrations', label: t('nav.migrations'), icon: ArrowLeftRight, color: '#7c3aed', end: false },
    { to: '/platform', label: t('nav.platform'), icon: Sliders, color: '#d97706', end: false },
    { to: '/access', label: t('nav.access'), icon: KeyRound, color: '#0284c7', end: false },
    { to: '/audits', label: t('nav.audits'), icon: FileClock, color: '#e11d48', end: false },
    { to: '/public', label: t('nav.publicBrowse'), icon: Compass, color: '#0891b2', end: false },
  ];

  const guestNav = [
    { to: '/public', label: t('nav.publicBrowse'), icon: Compass, color: '#0284c7', end: false },
  ];

  const navItems = isAuthenticated ? authNav : guestNav;

  return (
    <div className="flex min-h-screen" style={{ backgroundColor: 'var(--bg-canvas)' }}>
      <aside
        className="flex w-64 shrink-0 flex-col border-r px-3 py-4"
        style={{
          backgroundColor: 'var(--bg-sidebar)',
          borderColor: 'var(--border-default)',
        }}
      >
        <Link to={isAuthenticated ? '/' : '/public'} className="mb-6 flex items-center gap-3 px-2">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-gradient-to-br from-blue-600 via-indigo-600 to-cyan-500 text-white shadow-md shadow-blue-500/25">
            <svg viewBox="0 0 24 24" className="h-5 w-5" fill="none" stroke="currentColor" strokeWidth="2.1">
              <path d="M12 2L3 7v10l9 5 9-5V7l-9-5z" strokeLinejoin="round" />
              <path d="M12 22V12M3 7l9 5 9-5" strokeLinejoin="round" />
            </svg>
          </div>
          <div>
            <div className="text-base font-bold tracking-tight" style={{ color: 'var(--text-primary)' }}>
              Arka
            </div>
            <div className="text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
              {t('brand.subtitle')}
            </div>
          </div>
        </Link>

        <nav className="flex-1 space-y-1">
          {navItems.map((item) => {
            const Icon = item.icon;
            return (
              <NavLink
                key={item.to}
                to={item.to}
                end={item.end}
                className={({ isActive }) =>
                  `group flex items-center gap-2.5 rounded-lg px-3 py-2 text-sm font-medium transition-all ${
                    isActive ? 'shadow-xs' : 'hover:opacity-90'
                  }`
                }
                style={({ isActive }) => ({
                  backgroundColor: isActive ? 'var(--accent-soft)' : 'transparent',
                  color: isActive ? 'var(--accent-text)' : 'var(--text-secondary)',
                })}
              >
                <Icon className="h-4 w-4 shrink-0" style={{ color: item.color }} />
                <span>{item.label}</span>
              </NavLink>
            );
          })}
        </nav>

        <div
          className="mt-4 space-y-2 border-t pt-3"
          style={{ borderColor: 'var(--border-default)' }}
        >
          <a
            href="/api/v1/docs"
            target="_blank"
            rel="noreferrer"
            className="flex items-center gap-2 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors hover:bg-blue-500/10"
            style={{ color: 'var(--text-muted)' }}
          >
            <BookOpen className="h-3.5 w-3.5 text-blue-500" />
            <span>{t('nav.apiDocs')}</span>
          </a>

          {isAuthenticated ? (
            <div
              className="flex items-center justify-between rounded-xl border px-3 py-2.5"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-default)',
              }}
            >
              <div className="flex min-w-0 items-center gap-2.5">
                <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-gradient-to-br from-blue-600 to-violet-600 text-xs font-semibold text-white uppercase">
                  {(principal?.username ?? 'A').slice(0, 1)}
                </div>
                <div className="min-w-0">
                  <div
                    className="truncate text-xs font-semibold"
                    style={{ color: 'var(--text-primary)' }}
                  >
                    {principal?.username}
                  </div>
                  <div
                    className="text-[10px] font-medium uppercase tracking-wider"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    {principal?.role}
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
                className="cursor-pointer rounded-lg p-1.5 transition-colors hover:bg-rose-500/15 hover:text-rose-500"
                style={{ color: 'var(--text-muted)' }}
              >
                <LogOut className="h-4 w-4" />
              </button>
            </div>
          ) : (
            <Button
              variant="primary"
              className="w-full"
              onClick={() => navigate('/login')}
            >
              <LogIn className="h-3.5 w-3.5" />
              {t('nav.signIn')}
            </Button>
          )}
        </div>
      </aside>

      <div className="flex min-w-0 flex-1 flex-col">
        <header
          className="sticky top-0 z-20 flex h-14 items-center justify-between border-b px-8 backdrop-blur-md"
          style={{
            backgroundColor: 'color-mix(in srgb, var(--bg-surface) 84%, transparent)',
            borderColor: 'var(--border-default)',
          }}
        >
          <div className="flex items-center gap-2 text-xs" style={{ color: 'var(--text-muted)' }}>
            {!isAuthenticated && (
              <span className="inline-flex items-center gap-1.5 rounded-full border border-sky-500/25 bg-sky-500/10 px-2.5 py-0.5 font-medium text-sky-600 dark:text-sky-400">
                <Compass className="h-3 w-3" />
                {t('nav.guest')}
              </span>
            )}
          </div>

          <div className="flex items-center gap-2">
            <ThemeLangControls />
            {!isAuthenticated && (
              <Button size="sm" variant="primary" onClick={() => navigate('/login')}>
                <LogIn className="h-3.5 w-3.5" />
                {t('nav.signIn')}
              </Button>
            )}
          </div>
        </header>

        <main className="flex-1 overflow-y-auto px-8 py-6">
          <div className="mx-auto max-w-6xl">
            <Outlet />
          </div>
        </main>
      </div>
    </div>
  );
}
