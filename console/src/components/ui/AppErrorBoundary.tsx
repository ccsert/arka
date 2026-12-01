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

type ErrorBoundaryProps = {
  children: ReactNode;
  fallback?: (reset: () => void) => ReactNode;
};

export class AppErrorBoundary extends Component<ErrorBoundaryProps, { hasError: boolean }> {
  state = { hasError: false };

  static getDerivedStateFromError() {
    return { hasError: true };
  }

  render() {
    if (!this.state.hasError) return this.props.children;
    const { fallback } = this.props;
    return fallback ? fallback(() => this.setState({ hasError: false })) : <AppErrorFallback />;
  }
}
