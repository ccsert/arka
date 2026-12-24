import { useNavigate } from 'react-router-dom';
import { AlertTriangle, RefreshCw, ShieldOff } from 'lucide-react';
import { extractErrorInfo } from '../../lib/clipboard';
import { useI18n } from '../../lib/i18n';
import { Button } from './Button';
import { CopyButton } from './CopyButton';

export function ErrorState({
  error,
  title,
  onRetry,
  onReload,
  backTo,
  backLabel,
  compact = false,
}: {
  error?: unknown;
  title?: string;
  onRetry?: () => void;
  onReload?: () => void;
  backTo?: string;
  backLabel?: string;
  compact?: boolean;
}) {
  const { t } = useI18n();
  const navigate = useNavigate();
  const { message, requestId } = extractErrorInfo(error, t('error.genericDesc'));

  return (
    <div
      className={`flex flex-col items-center justify-center text-center ${
        compact ? 'px-4 py-6' : 'px-6 py-16'
      }`}
    >
      <span
        className="mb-3 flex h-10 w-10 items-center justify-center rounded-lg border"
        style={{
          backgroundColor: 'var(--status-danger-bg)',
          borderColor: 'var(--status-danger-border)',
          color: 'var(--status-danger-text)',
        }}
      >
        <AlertTriangle className="h-5 w-5" />
      </span>
      <h2 className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
        {title ?? t('error.loadFailed')}
      </h2>
      <p className="mt-1 max-w-md text-xs leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
        {message}
      </p>
      {requestId && (
        <div
          className="mt-2 inline-flex items-center gap-1 rounded border px-2 py-0.5 font-mono text-[11px]"
          style={{
            borderColor: 'var(--border-subtle)',
            backgroundColor: 'var(--bg-subtle)',
            color: 'var(--text-muted)',
          }}
        >
          <span>Request ID: {requestId}</span>
          <CopyButton value={requestId} />
        </div>
      )}
      {(onRetry || onReload || backTo) && (
        <div className="mt-4 flex flex-wrap items-center justify-center gap-2">
          {backTo && (
            <Button size="sm" variant="secondary" onClick={() => navigate(backTo)}>
              {backLabel ?? t('common.back')}
            </Button>
          )}
          {onRetry && (
            <Button size="sm" variant="primary" onClick={onRetry}>
              <RefreshCw className="h-3.5 w-3.5" />
              {t('common.retry')}
            </Button>
          )}
          {onReload && (
            <Button size="sm" variant="secondary" onClick={onReload}>
              {t('common.reloadPage')}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

export function ForbiddenState() {
  const { t } = useI18n();
  const navigate = useNavigate();
  return (
    <div className="flex flex-col items-center justify-center px-6 py-20 text-center">
      <span
        className="mb-3 flex h-11 w-11 items-center justify-center rounded-lg border"
        style={{
          backgroundColor: 'var(--status-warning-bg)',
          borderColor: 'var(--status-warning-border)',
          color: 'var(--status-warning-text)',
        }}
      >
        <ShieldOff className="h-5 w-5" />
      </span>
      <div
        className="mb-1 rounded border px-2 py-0.5 font-mono text-[10px] font-semibold"
        style={{
          backgroundColor: 'var(--bg-subtle)',
          borderColor: 'var(--border-subtle)',
          color: 'var(--text-muted)',
        }}
      >
        403 FORBIDDEN
      </div>
      <h1 className="mt-1 text-base font-semibold" style={{ color: 'var(--text-primary)' }}>
        {t('rbac.forbiddenTitle')}
      </h1>
      <p className="mt-1 max-w-md text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
        {t('rbac.forbiddenDesc')}
      </p>
      <div className="mt-5 flex flex-wrap items-center justify-center gap-2">
        <Button size="sm" variant="primary" onClick={() => navigate('/')}>
          {t('rbac.backHome')}
        </Button>
        <Button size="sm" variant="secondary" onClick={() => navigate('/repositories')}>
          {t('nav.repositories')}
        </Button>
      </div>
    </div>
  );
}
