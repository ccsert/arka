import { useEffect, useRef, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { AlertCircle, ArrowLeft, Loader2 } from 'lucide-react';
import { completeOidcCallback } from '../client/sdk.gen';
import { BrandLogo } from '../components/ui/BrandLogo';
import { ThemeLangControls } from '../components/ui/Button';
import { unwrap } from '../lib/api';
import { directoryReturn, directoryReturnKey } from '../lib/directoryLinks';
import { useAuth } from '../lib/auth';
import { useBranding } from '../lib/branding';
import { useI18n } from '../lib/i18n';

export const OIDC_PROVIDER_STORAGE_KEY = 'arka_oidc_provider';

export function OidcCallbackPage() {
  const [searchParams] = useSearchParams();
  const { setToken } = useAuth();
  const { branding } = useBranding();
  const { t } = useI18n();
  const navigate = useNavigate();
  const startedRef = useRef(false);
  const [errorMessage, setErrorMessage] = useState('');

  useEffect(() => {
    if (startedRef.current) return;
    startedRef.current = true;

    const idpError = searchParams.get('error');
    const idpErrorDesc = searchParams.get('error_description');
    if (idpError) {
      setErrorMessage(idpErrorDesc ? `${idpError}: ${idpErrorDesc}` : idpError);
      return;
    }

    const code = searchParams.get('code')?.trim() ?? '';
    const state = searchParams.get('state')?.trim() ?? '';
    const provider =
      searchParams.get('provider')?.trim() ||
      sessionStorage.getItem(OIDC_PROVIDER_STORAGE_KEY)?.trim() ||
      '';

    if (!code || !state || !provider) {
      setErrorMessage(t('oidc.missingParams'));
      return;
    }

    void (async () => {
      try {
        const res = unwrap(
          await completeOidcCallback({
            path: { provider },
            body: { code, state },
          }),
        );
        sessionStorage.removeItem(OIDC_PROVIDER_STORAGE_KEY);
        const destination = directoryReturn(sessionStorage.getItem(directoryReturnKey));
        sessionStorage.removeItem(directoryReturnKey);
        setToken(res.token);
        navigate(destination, { replace: true });
      } catch (err) {
        setErrorMessage(err instanceof Error ? err.message : t('oidc.failed'));
      }
    })();
  }, [navigate, searchParams, setToken, t]);

  return (
    <div
      className="relative flex min-h-screen flex-col items-center justify-center px-4"
      style={{ backgroundColor: 'var(--bg-app)' }}
    >
      <div className="absolute top-4 right-5">
        <ThemeLangControls />
      </div>

      <div
        className="w-full max-w-sm rounded-xl border p-6"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        <div className="mb-4 flex items-center gap-2.5">
          <BrandLogo size={28} className="shrink-0" />
          <div>
            <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
              {t('oidc.title')}
            </h1>
            <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
              {branding.subtitle || t('brand.subtitle')}
            </p>
          </div>
        </div>

        {errorMessage ? (
          <div className="space-y-4">
            <div
              className="flex items-start gap-2 rounded-md border px-3 py-2.5 text-xs"
              style={{
                borderColor: 'var(--status-danger-border)',
                backgroundColor: 'var(--status-danger-bg)',
                color: 'var(--status-danger-text)',
              }}
            >
              <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <div className="min-w-0 break-words">
                <div className="font-medium">{t('oidc.failed')}</div>
                <div className="mt-0.5 opacity-90">{errorMessage}</div>
              </div>
            </div>
            <Link
              to="/login"
              className="inline-flex h-8 w-full items-center justify-center gap-1.5 rounded-md border text-[13px] font-medium transition-colors hover:bg-[var(--bg-hover)]"
              style={{
                backgroundColor: 'var(--bg-surface)',
                borderColor: 'var(--border-strong)',
                color: 'var(--text-primary)',
              }}
            >
              <ArrowLeft className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
              {t('oidc.backLogin')}
            </Link>
          </div>
        ) : (
          <div
            className="flex items-center gap-2.5 rounded-md border px-3 py-3 text-xs"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            <Loader2 className="h-4 w-4 shrink-0 motion-safe:animate-spin" style={{ color: 'var(--accent)' }} />
            <span>{t('oidc.processing')}</span>
          </div>
        )}
      </div>
    </div>
  );
}
