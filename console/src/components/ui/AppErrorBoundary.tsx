import { Component, type ReactNode } from 'react';
import { useI18n } from '../../lib/i18n';
import { ErrorState } from './ErrorState';

function AppErrorFallback() {
  const { t } = useI18n();
  return (
    <main className="flex min-h-screen items-center justify-center bg-[var(--bg-app)]">
      <div role="alert">
        <ErrorState
          title={t('error.appTitle')}
          error={t('error.appDescription')}
          onRetry={() => window.location.reload()}
        />
      </div>
    </main>
  );
}

export class AppErrorBoundary extends Component<{ children: ReactNode }, { hasError: boolean }> {
  state = { hasError: false };

  static getDerivedStateFromError() {
    return { hasError: true };
  }

  render() {
    return this.state.hasError ? <AppErrorFallback /> : this.props.children;
  }
}
