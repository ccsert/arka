import { useEffect, useRef, useState, type MouseEvent } from 'react';
import { Download, Loader2 } from 'lucide-react';
import { getStoredToken } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { useToast } from './ui/Toast';

export function AssetDownloadLink({ path, filename, authenticated, compact = false, manifest = false, showFilename = false }: {
  path: string;
  filename: string;
  authenticated: boolean;
  compact?: boolean;
  manifest?: boolean;
  showFilename?: boolean;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const active = useRef<AbortController | null>(null);
  useEffect(() => () => active.current?.abort(), [path]);
  const label = showFilename ? filename : t(manifest ? 'inspector.downloadManifest' : 'common.download');
  const downloadPrivateAsset = async (event: MouseEvent<HTMLAnchorElement>) => {
    if (!authenticated) return;
    event.preventDefault();
    if (active.current) {
      active.current.abort();
      return;
    }
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    try {
      const token = getStoredToken();
      const url = new URL(path, window.location.origin);
      if (url.username || url.password) throw new Error('Invalid asset download URL');
      if (!token || url.origin !== window.location.origin) throw new Error('Invalid asset download origin');
      if (/^\/api(?:\/|$)/i.test(decodeURIComponent(url.pathname).replace(/\/+/g, '/'))) throw new Error('Invalid protocol path');
      const response = await fetch(url, {
        headers: { Authorization: 'Bearer ' + token, 'X-Arka-Download': 'stream' },
        mode: 'same-origin', redirect: 'error', signal: controller.signal,
      });
      if (!response.ok) throw new Error('Asset download failed (' + response.status + ')');
      const objectUrl = URL.createObjectURL(await response.blob());
      try {
        const link = document.createElement('a');
        link.href = objectUrl;
        link.download = filename;
        document.body.append(link);
        link.click();
        link.remove();
      } finally {
        URL.revokeObjectURL(objectUrl);
      }
    } catch {
      if (!controller.signal.aborted) toast.error(t('inspector.downloadFailed'));
    } finally {
      active.current = null;
      setBusy(false);
    }
  };

  if (!path) return null;
  return <a href={path} download={filename} title={busy ? t('common.cancel') : label} aria-label={busy ? t('common.cancel') : label}
    onClick={(event) => void downloadPrivateAsset(event)}
    className={showFilename
      ? 'inline-flex min-w-0 items-center gap-2 py-2.5 text-[var(--accent)] hover:underline [overflow-wrap:anywhere]'
      : compact
      ? 'inline-flex rounded p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]'
      : 'inline-flex h-8 shrink-0 items-center gap-1.5 rounded-md border border-[var(--border-strong)] px-2.5 text-xs font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]'}>
    {busy ? <Loader2 className="h-3.5 w-3.5 motion-safe:animate-spin" /> : <Download className="h-3.5 w-3.5" />}
    {!compact && <bdi>{busy ? t('common.cancel') : label}</bdi>}
  </a>;
}
