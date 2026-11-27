import type { ReactElement } from 'react';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom';
import { Layout } from './components/Layout';
import { ForbiddenState } from './components/ui/ErrorState';
import { useAuth } from './lib/auth';
import {
  canAccessAuditsPage,
  canAccessPlatformPage,
  isPlatformAdmin,
} from './lib/m2Payloads';
import { AccessPage } from './pages/AccessPage';
import { AuditsPage } from './pages/AuditsPage';
import { JobsPage } from './pages/JobsPage';
import { LoginPage } from './pages/LoginPage';
import { MigrationsPage } from './pages/MigrationsPage';
import { OidcCallbackPage } from './pages/OidcCallbackPage';
import { OverviewPage } from './pages/OverviewPage';
import { PlatformPage } from './pages/PlatformPage';
import { PublicPortalPage } from './pages/PublicPortalPage';
import { RepositoriesPage } from './pages/RepositoriesPage';
import { RepositoryDetailPage } from './pages/RepositoryDetailPage';
import { SearchPage } from './pages/SearchPage';
import { StoragePoolsPage } from './pages/StoragePoolsPage';

function GuardedRoute({ allowed, children }: { allowed: boolean; children: ReactElement }) {
  return allowed ? children : <ForbiddenState />;
}

export function App() {
  const { principal, loading } = useAuth();
  const isAuthenticated = Boolean(principal?.authenticated);
  const isAdmin = isPlatformAdmin(principal);
  const canPlatform = canAccessPlatformPage(principal);
  const canAudits = canAccessAuditsPage(principal);

  if (loading) {
    return (
      <div
        className="flex min-h-screen items-center justify-center text-sm"
        style={{ backgroundColor: 'var(--bg-app)', color: 'var(--text-muted)' }}
      >
        Arka...
      </div>
    );
  }

  return (
    <BrowserRouter>
      <Routes>
        <Route
          path="/login"
          element={isAuthenticated ? <Navigate to="/" replace /> : <LoginPage />}
        />
        <Route path="/auth/oidc/callback" element={<OidcCallbackPage />} />

        <Route element={<Layout />}>
          {/* Anonymous Public Portal & Global Search — always accessible with RBAC-filtered results */}
          <Route path="/public" element={<PublicPortalPage />} />
          <Route path="/public/repositories/:id" element={<RepositoryDetailPage publicMode />} />
          <Route path="/search" element={<SearchPage />} />

          {/* Authenticated Management Console */}
          {isAuthenticated ? (
            <>
              <Route index element={<OverviewPage />} />
              <Route path="/repositories" element={<RepositoriesPage />} />
              <Route path="/repositories/:id" element={<RepositoryDetailPage />} />
              <Route path="/storage-pools" element={<GuardedRoute allowed={isAdmin}><StoragePoolsPage /></GuardedRoute>} />
              <Route path="/jobs" element={<GuardedRoute allowed={isAdmin}><JobsPage /></GuardedRoute>} />
              <Route path="/migrations" element={<GuardedRoute allowed={isAdmin}><MigrationsPage /></GuardedRoute>} />
              <Route path="/platform" element={<GuardedRoute allowed={canPlatform}><PlatformPage /></GuardedRoute>} />
              <Route path="/access" element={<AccessPage />} />
              <Route path="/audits" element={<GuardedRoute allowed={canAudits}><AuditsPage /></GuardedRoute>} />
              <Route path="*" element={<Navigate to="/" replace />} />
            </>
          ) : (
            <Route path="*" element={<Navigate to="/public" replace />} />
          )}
        </Route>
      </Routes>
    </BrowserRouter>
  );
}
