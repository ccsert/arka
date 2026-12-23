import { Suspense, lazy, type ReactElement } from 'react';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom';
import { Layout } from './components/Layout';
import { ForbiddenState } from './components/ui/ErrorState';
import { RouteFallback } from './components/ui/RouteFallback';
import { useAuth } from './lib/auth';
import {
  canAccessAuditsPage,
  canAccessPlatformPage,
  isPlatformAdmin,
} from './lib/m2Payloads';

/**
 * Route-level dynamic import loaders.
 * Each page (and its route-exclusive heavy subcomponents such as MigrationCutoverWorkbench,
 * RepositoryBrowser, RepositorySecurityTab, ScannerStatusCard, etc.) splits into its own chunk.
 */
export const ROUTE_LOADERS = {
  access: () => import('./pages/AccessPage').then((m) => ({ default: m.AccessPage })),
  assetReview: () => import('./pages/AssetReviewPage').then((m) => ({ default: m.AssetReviewPage })),
  audits: () => import('./pages/AuditsPage').then((m) => ({ default: m.AuditsPage })),
  builds: () => import('./pages/BuildsPage').then((m) => ({ default: m.BuildsPage })),
  recovery: () => import('./pages/RecoveryPage').then((m) => ({ default: m.RecoveryPage })),
  retention: () => import('./pages/RetentionLibraryPage').then((m) => ({ default: m.RetentionLibraryPage })),
  jobs: () => import('./pages/JobsPage').then((m) => ({ default: m.JobsPage })),
  login: () => import('./pages/LoginPage').then((m) => ({ default: m.LoginPage })),
  migrations: () => import('./pages/MigrationsPage').then((m) => ({ default: m.MigrationsPage })),
  oidcCallback: () =>
    import('./pages/OidcCallbackPage').then((m) => ({ default: m.OidcCallbackPage })),
  overview: () => import('./pages/OverviewPage').then((m) => ({ default: m.OverviewPage })),
  platform: () => import('./pages/PlatformPage').then((m) => ({ default: m.PlatformPage })),
  publicPortal: () =>
    import('./pages/PublicPortalPage').then((m) => ({ default: m.PublicPortalPage })),
  repositories: () =>
    import('./pages/RepositoriesPage').then((m) => ({ default: m.RepositoriesPage })),
  directory: () => import('./pages/DirectoryPage').then((m) => ({ default: m.DirectoryPage })),
  repositoryDetail: () =>
    import('./pages/RepositoryDetailPage').then((m) => ({ default: m.RepositoryDetailPage })),
  search: () => import('./pages/SearchPage').then((m) => ({ default: m.SearchPage })),
  storagePools: () =>
    import('./pages/StoragePoolsPage').then((m) => ({ default: m.StoragePoolsPage })),
} as const;

const AccessPage = lazy(ROUTE_LOADERS.access);
const AssetReviewPage = lazy(ROUTE_LOADERS.assetReview);
const AuditsPage = lazy(ROUTE_LOADERS.audits);
const BuildsPage = lazy(ROUTE_LOADERS.builds);
const RecoveryPage = lazy(ROUTE_LOADERS.recovery);
const RetentionLibraryPage = lazy(ROUTE_LOADERS.retention);
const JobsPage = lazy(ROUTE_LOADERS.jobs);
const LoginPage = lazy(ROUTE_LOADERS.login);
const MigrationsPage = lazy(ROUTE_LOADERS.migrations);
const OidcCallbackPage = lazy(ROUTE_LOADERS.oidcCallback);
const OverviewPage = lazy(ROUTE_LOADERS.overview);
const PlatformPage = lazy(ROUTE_LOADERS.platform);
const PublicPortalPage = lazy(ROUTE_LOADERS.publicPortal);
const RepositoriesPage = lazy(ROUTE_LOADERS.repositories);
const DirectoryPage = lazy(ROUTE_LOADERS.directory);
const RepositoryDetailPage = lazy(ROUTE_LOADERS.repositoryDetail);
const SearchPage = lazy(ROUTE_LOADERS.search);
const StoragePoolsPage = lazy(ROUTE_LOADERS.storagePools);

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
    return <RouteFallback fullScreen />;
  }

  return (
    <BrowserRouter>
      <Suspense fallback={<RouteFallback fullScreen />}>
        <Routes>
          <Route
            path="/login"
            element={isAuthenticated ? <Navigate to="/" replace /> : <LoginPage />}
          />
          <Route path="/auth/oidc/callback" element={<OidcCallbackPage />} />

          <Route path="/directory/:id" element={isAuthenticated ? <DirectoryPage /> : <LoginPage />} />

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
                <Route path="/builds" element={<BuildsPage />} />
                <Route
                  path="/storage-pools"
                  element={
                    <GuardedRoute allowed={isAdmin}>
                      <StoragePoolsPage />
                    </GuardedRoute>
                  }
                />
                <Route path="/asset-review" element={<GuardedRoute allowed={isAdmin}><AssetReviewPage /></GuardedRoute>} />
                <Route path="/recycle-bin" element={<GuardedRoute allowed={isAdmin}><RecoveryPage /></GuardedRoute>} />
                <Route path="/retention" element={<GuardedRoute allowed={isAdmin}><RetentionLibraryPage /></GuardedRoute>} />
                <Route
                  path="/jobs"
                  element={
                    <GuardedRoute allowed={isAdmin}>
                      <JobsPage />
                    </GuardedRoute>
                  }
                />
                <Route
                  path="/migrations"
                  element={
                    <GuardedRoute allowed={isAdmin}>
                      <MigrationsPage />
                    </GuardedRoute>
                  }
                />
                <Route
                  path="/platform"
                  element={
                    <GuardedRoute allowed={canPlatform}>
                      <PlatformPage />
                    </GuardedRoute>
                  }
                />
                <Route path="/access" element={<AccessPage />} />
                <Route
                  path="/audits"
                  element={
                    <GuardedRoute allowed={canAudits}>
                      <AuditsPage />
                    </GuardedRoute>
                  }
                />
                <Route path="*" element={<Navigate to="/" replace />} />
              </>
            ) : (
              <Route path="*" element={<Navigate to="/public" replace />} />
            )}
          </Route>
        </Routes>
      </Suspense>
    </BrowserRouter>
  );
}
