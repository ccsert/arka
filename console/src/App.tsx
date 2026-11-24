import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom';
import { Layout } from './components/Layout';
import { useAuth } from './lib/auth';
import { AccessPage } from './pages/AccessPage';
import { AuditsPage } from './pages/AuditsPage';
import { LoginPage } from './pages/LoginPage';
import { MigrationsPage } from './pages/MigrationsPage';
import { OverviewPage } from './pages/OverviewPage';
import { PlatformPage } from './pages/PlatformPage';
import { RepositoriesPage } from './pages/RepositoriesPage';
import { RepositoryDetailPage } from './pages/RepositoryDetailPage';

export function App() {
  const { principal, loading } = useAuth();

  if (loading) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-zinc-950 text-sm text-zinc-400">
        Connecting to Arka...
      </div>
    );
  }

  if (!principal) {
    return <LoginPage />;
  }

  return (
    <BrowserRouter>
      <Routes>
        <Route element={<Layout />}>
          <Route index element={<OverviewPage />} />
          <Route path="/repositories" element={<RepositoriesPage />} />
          <Route path="/repositories/:id" element={<RepositoryDetailPage />} />
          <Route path="/migrations" element={<MigrationsPage />} />
          <Route path="/platform" element={<PlatformPage />} />
          <Route path="/access" element={<AccessPage />} />
          <Route path="/audits" element={<AuditsPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
      </Routes>
    </BrowserRouter>
  );
}
