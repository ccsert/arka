import { NavLink, Outlet } from 'react-router-dom';
import {
  ArrowLeftRight,
  Box,
  Database,
  FileClock,
  KeyRound,
  LayoutDashboard,
  LogOut,
  Sliders,
} from 'lucide-react';
import { useAuth } from '../lib/auth';

const navItems = [
  { to: '/', label: 'Overview', icon: LayoutDashboard, end: true },
  { to: '/repositories', label: 'Repositories', icon: Database, end: false },
  { to: '/migrations', label: 'Nexus Migration', icon: ArrowLeftRight, end: false },
  { to: '/platform', label: 'Platform & GC', icon: Sliders, end: false },
  { to: '/access', label: 'Access & Tokens', icon: KeyRound, end: false },
  { to: '/audits', label: 'Audit Log', icon: FileClock, end: false },
] as const;

export function Layout() {
  const { principal, logout } = useAuth();

  return (
    <div className="flex min-h-screen bg-zinc-950 text-zinc-100">
      <aside className="flex w-60 flex-col border-r border-zinc-800/80 bg-zinc-950/90 px-3 py-4">
        <div className="mb-6 flex items-center gap-2.5 px-2.5">
          <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-indigo-500/15 text-indigo-400 ring-1 ring-indigo-500/30">
            <Box className="h-4 w-4" />
          </div>
          <div>
            <div className="text-sm font-semibold tracking-tight text-zinc-100">Arka</div>
            <div className="text-[11px] text-zinc-500">Artifact Registry v1</div>
          </div>
        </div>

        <nav className="flex-1 space-y-1">
          {navItems.map((item) => {
            const Icon = item.icon;
            return (
              <NavLink
                key={item.to}
                to={item.to}
                end={item.end}
                className={({ isActive }) =>
                  `flex items-center gap-2.5 rounded-md px-2.5 py-2 text-sm transition-colors ${
                    isActive
                      ? 'bg-zinc-800/90 font-medium text-zinc-50'
                      : 'text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200'
                  }`
                }
              >
                <Icon className="h-4 w-4 shrink-0" />
                <span>{item.label}</span>
              </NavLink>
            );
          })}
        </nav>

        <div className="mt-4 border-t border-zinc-800/80 pt-3">
          <div className="flex items-center justify-between px-2">
            <div className="min-w-0">
              <div className="truncate text-xs font-medium text-zinc-200">
                {principal?.username ?? 'anonymous'}
              </div>
              <div className="text-[11px] uppercase tracking-wider text-zinc-500">
                {principal?.role ?? 'guest'}
              </div>
            </div>
            <button
              type="button"
              onClick={logout}
              title="Sign out"
              className="rounded-md p-1.5 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-100"
            >
              <LogOut className="h-4 w-4" />
            </button>
          </div>
        </div>
      </aside>

      <main className="flex-1 overflow-y-auto px-8 py-6">
        <div className="mx-auto max-w-6xl">
          <Outlet />
        </div>
      </main>
    </div>
  );
}
