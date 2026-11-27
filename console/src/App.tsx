import type { ReactElement } from 'react';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom';
import { Layout } from './components/Layout';
import { ForbiddenState } from './components/ui/ErrorState';
import { useAuth } from './lib/auth';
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

function AdminRoute({ isAdmin, children }: { isAdmin: boolean; children: ReactElement }) {
  return isAdmin ? children : <ForbiddenState />;
}

export function App() {
  const { principal, loading } = useAuth();
  const isAuthenticated = Boolean(principal?.authenticated);
  const isAdmin = isAuthenticated && principal?.role === 'admin';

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
              <Route path="/storage-pools" element={<AdminRoute isAdmin={isAdmin}><StoragePoolsPage /></AdminRoute>} />
              <Route path="/jobs" element={<AdminRoute isAdmin={isAdmin}><JobsPage /></AdminRoute>} />
              <Route path="/migrations" element={<AdminRoute isAdmin={isAdmin}><MigrationsPage /></AdminRoute>} />
              <Route path="/platform" element={<AdminRoute isAdmin={isAdmin}><PlatformPage /></AdminRoute>} />
              <Route path="/access" element={<AccessPage />} />
              <Route path="/audits" element={<AdminRoute isAdmin={isAdmin}><AuditsPage /></AdminRoute>} />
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
