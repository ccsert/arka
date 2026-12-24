import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { App } from './App';
import { AppErrorBoundary } from './components/ui/AppErrorBoundary';
import { ToastProvider } from './components/ui/Toast';
import { AuthProvider } from './lib/auth';
import { BrandingProvider } from './lib/branding';
import { I18nProvider } from './lib/i18n';
import { shouldRetryQuery } from './lib/queryRetry';
import { ThemeProvider } from './lib/theme';
import './index.css';

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 10_000,
      refetchOnWindowFocus: false,
      retry: shouldRetryQuery,
    },
  },
});

const rootEl = document.getElementById('root');
if (!rootEl) {
  throw new Error('Root element #root not found');
}

createRoot(rootEl).render(
  <StrictMode>
    <ThemeProvider>
      <I18nProvider>
        <AppErrorBoundary>
          <ToastProvider>
            <QueryClientProvider client={queryClient}>
              <BrandingProvider>
                <AuthProvider>
                  <App />
                </AuthProvider>
              </BrandingProvider>
            </QueryClientProvider>
          </ToastProvider>
        </AppErrorBoundary>
      </I18nProvider>
    </ThemeProvider>
  </StrictMode>,
);
