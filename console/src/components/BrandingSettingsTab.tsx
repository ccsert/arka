import { useEffect, useState, type FormEvent } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Moon, RotateCcw, Sun, Trash2 } from 'lucide-react';
import { resetSystemBranding, updateSystemBranding } from '../client/sdk.gen';
import { BrandLogo } from './ui/BrandLogo';
import { Button } from './ui/Button';
import { ConfirmDialog } from './ui/ConfirmDialog';
import { FileDropzone } from './ui/FileDropzone';
import { TextInput } from './ui/Input';
import { useToast } from './ui/Toast';
import { unwrap } from '../lib/api';
import { useBranding } from '../lib/branding';
import { useI18n } from '../lib/i18n';

const MAX_LOGO_BYTES = 256 * 1024;
const ACCEPTED_LOGO_MIME = new Set([
  'image/png',
  'image/webp',
  'image/jpeg',
  'image/svg+xml',
  'image/x-icon',
  'image/vnd.microsoft.icon',
]);

function readFileAsDataURL(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === 'string') {
        resolve(reader.result);
      } else {
        reject(new Error('Failed to read image file'));
      }
    };
    reader.onerror = () => reject(new Error('Failed to read image file'));
    reader.readAsDataURL(file);
  });
}

export function BrandingSettingsTab() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const { branding } = useBranding();

  const [siteName, setSiteName] = useState(branding.siteName);
  const [subtitle, setSubtitle] = useState(branding.subtitle ?? '');
  const [lightFile, setLightFile] = useState<File | null>(null);
  const [darkFile, setDarkFile] = useState<File | null>(null);
  const [lightPreview, setLightPreview] = useState<string>(branding.lightLogoDataUrl ?? '');
  const [darkPreview, setDarkPreview] = useState<string>(branding.darkLogoDataUrl ?? '');
  const [clearLight, setClearLight] = useState(false);
  const [clearDark, setClearDark] = useState(false);
  const [formError, setFormError] = useState('');
  const [confirmResetOpen, setConfirmResetOpen] = useState(false);

  useEffect(() => {
    setSiteName(branding.siteName);
    setSubtitle(branding.subtitle ?? '');
    setLightPreview(branding.lightLogoDataUrl ?? '');
    setDarkPreview(branding.darkLogoDataUrl ?? '');
    setLightFile(null);
    setDarkFile(null);
    setClearLight(false);
    setClearDark(false);
  }, [branding.siteName, branding.subtitle, branding.lightLogoDataUrl, branding.darkLogoDataUrl]);

  const handleSelectFile = async (variant: 'light' | 'dark', file: File | null) => {
    setFormError('');
    if (!file) {
      if (variant === 'light') {
        setLightFile(null);
        setLightPreview(clearLight ? '' : branding.lightLogoDataUrl ?? '');
      } else {
        setDarkFile(null);
        setDarkPreview(clearDark ? '' : branding.darkLogoDataUrl ?? '');
      }
      return;
    }
    if (!ACCEPTED_LOGO_MIME.has(file.type)) {
      setFormError(t('branding.invalidType'));
      return;
    }
    if (file.size > MAX_LOGO_BYTES) {
      setFormError(t('branding.fileTooLarge'));
      return;
    }
    try {
      const dataUrl = await readFileAsDataURL(file);
      if (variant === 'light') {
        setLightFile(file);
        setLightPreview(dataUrl);
        setClearLight(false);
      } else {
        setDarkFile(file);
        setDarkPreview(dataUrl);
        setClearDark(false);
      }
    } catch {
      setFormError(t('branding.readFailed'));
    }
  };

  const saveMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await updateSystemBranding({
          body: {
            siteName: siteName.trim(),
            subtitle: subtitle.trim(),
            lightLogoDataUrl: lightFile ? lightPreview : undefined,
            darkLogoDataUrl: darkFile ? darkPreview : undefined,
            clearLightLogo: clearLight || undefined,
            clearDarkLogo: clearDark || undefined,
          },
        }),
      ),
    onSuccess: (updated) => {
      qc.setQueryData(['system', 'branding'], updated);
      toast.success(t('branding.saved'));
    },
    onError: (err) => toast.apiError(err),
  });

  const resetMut = useMutation({
    mutationFn: async () => unwrap(await resetSystemBranding()),
    onSuccess: (updated) => {
      setConfirmResetOpen(false);
      qc.setQueryData(['system', 'branding'], updated);
      toast.success(t('branding.resetDone'));
    },
    onError: (err) => {
      setConfirmResetOpen(false);
      toast.apiError(err);
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setFormError('');
    saveMut.mutate();
  };

  const previewName = siteName.trim() || 'Arka';
  const previewSubtitle = subtitle.trim() || t('brand.subtitle');

  const changed = siteName !== branding.siteName || subtitle !== (branding.subtitle ?? '')
    || lightFile || darkFile || clearLight || clearDark;
  return (
    <div>
      <div className="grid grid-cols-1 max-w-6xl gap-6 px-4 py-5 md:px-6 lg:grid-cols-12">
        {/* Form Column */}
        <form onSubmit={handleSubmit} className="min-w-0 space-y-4 lg:col-span-7">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <TextInput
              label={t('branding.fieldSiteName')}
              value={siteName}
              onChange={setSiteName}
              maxLength={64}
              placeholder="Arka"
              hint={t('branding.fieldSiteNameHint')}
            />
            <TextInput
              label={t('branding.fieldSubtitle')}
              value={subtitle}
              onChange={setSubtitle}
              maxLength={120}
              placeholder={t('brand.subtitle')}
              hint={t('branding.fieldSubtitleHint')}
            />
          </div>

          <div
            className="grid grid-cols-1 gap-4 border-t pt-5 sm:grid-cols-2"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            {/* Light Logo Uploader */}
            <div
              className="space-y-3 rounded-lg border p-4"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              <div className="flex items-center justify-between">
                <span className="flex items-center gap-1.5 text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                  <Sun className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
                  {t('branding.lightLogoLabel')}
                </span>
                {(lightPreview || branding.hasLightLogo) && !clearLight && (
                  <button
                    type="button"
                    onClick={() => {
                      setLightFile(null);
                      setLightPreview('');
                      setClearLight(true);
                    }}
                    className="inline-flex cursor-pointer items-center gap-1 rounded px-1.5 py-0.5 text-[11px] hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    <Trash2 className="h-3 w-3" />
                    {t('branding.clearLogo')}
                  </button>
                )}
              </div>
              <div
                className="flex h-16 items-center justify-center rounded-md border"
                style={{
                  backgroundColor: '#ffffff',
                  borderColor: '#e6e8ec',
                }}
              >
                <BrandLogo
                  size={36}
                  themeOverride="light"
                  lightLogoUrl={lightPreview}
                  darkLogoUrl=""
                  altOverride={previewName}
                />
              </div>
              <FileDropzone
                file={lightFile}
                onFileChange={(f) => void handleSelectFile('light', f)}
                placeholder={t('branding.uploadPlaceholder')}
                accept="image/png,image/webp,image/jpeg,image/svg+xml,image/x-icon"
              />
            </div>

            {/* Dark Logo Uploader */}
            <div
              className="space-y-3 rounded-lg border p-4"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              <div className="flex items-center justify-between">
                <span className="flex items-center gap-1.5 text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                  <Moon className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
                  {t('branding.darkLogoLabel')}
                </span>
                {(darkPreview || branding.hasDarkLogo) && !clearDark && (
                  <button
                    type="button"
                    onClick={() => {
                      setDarkFile(null);
                      setDarkPreview('');
                      setClearDark(true);
                    }}
                    className="inline-flex cursor-pointer items-center gap-1 rounded px-1.5 py-0.5 text-[11px] hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    <Trash2 className="h-3 w-3" />
                    {t('branding.clearLogo')}
                  </button>
                )}
              </div>
              <div
                className="flex h-16 items-center justify-center rounded-md border"
                style={{
                  backgroundColor: '#0a0b0d',
                  borderColor: 'rgba(255,255,255,0.12)',
                }}
              >
                <BrandLogo
                  size={36}
                  themeOverride="dark"
                  lightLogoUrl=""
                  darkLogoUrl={darkPreview}
                  altOverride={previewName}
                />
              </div>
              <FileDropzone
                file={darkFile}
                onFileChange={(f) => void handleSelectFile('dark', f)}
                placeholder={t('branding.uploadPlaceholder')}
                accept="image/png,image/webp,image/jpeg,image/svg+xml,image/x-icon"
              />
            </div>
          </div>

          <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
            {t('branding.logoHint')}
          </p>

          {formError && (
            <div
              className="rounded-md border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--status-danger-bg)',
                borderColor: 'var(--status-danger-border)',
                color: 'var(--status-danger-text)',
              }}
            >
              {formError}
            </div>
          )}

          <div className="flex flex-wrap items-center gap-2 pt-1">
            <Button type="submit" variant="primary" disabled={!changed || saveMut.isPending || resetMut.isPending}>
              {saveMut.isPending ? t('common.saving') : t('branding.saveBtn')}
            </Button>
            <Button
              type="button"
              variant="secondary"
              disabled={resetMut.isPending || saveMut.isPending || !branding.isCustom}
              onClick={() => setConfirmResetOpen(true)}
            >
              <RotateCcw className="h-3.5 w-3.5" />
              {t('branding.resetBtn')}
            </Button>
          </div>
        </form>

        {/* Live Dual-Theme Preview Column */}
        <div className="min-w-0 space-y-3 lg:col-span-5">
          <div className="text-xs font-semibold" style={{ color: 'var(--text-secondary)' }}>
            {t('branding.previewTitle')}
          </div>

          {/* Light Theme Mini Preview */}
          <div
            className="overflow-hidden rounded-lg border"
            style={{ backgroundColor: '#f4f5f7', borderColor: '#e6e8ec' }}
          >
            <div className="flex items-center justify-between border-b px-3.5 py-2" style={{ borderColor: '#e6e8ec' }}>
              <span className="inline-flex items-center gap-1.5 text-[10px] font-medium uppercase tracking-wider" style={{ color: '#6c7482' }}>
                <Sun className="h-3 w-3" /> {t('theme.light')}
              </span>
            </div>
            <div className="flex items-center gap-3 p-4">
              <BrandLogo
                size={32}
                themeOverride="light"
                lightLogoUrl={lightPreview}
                darkLogoUrl={darkPreview}
                altOverride={previewName}
              />
              <div className="min-w-0">
                <div className="truncate text-sm font-semibold" style={{ color: '#101318' }}>
                  {previewName}
                </div>
                <div className="truncate text-[11px]" style={{ color: '#6c7482' }}>
                  {previewSubtitle}
                </div>
              </div>
            </div>
          </div>

          {/* Dark Theme Mini Preview */}
          <div
            className="overflow-hidden rounded-lg border"
            style={{ backgroundColor: '#0a0b0d', borderColor: 'rgba(255,255,255,0.10)' }}
          >
            <div className="flex items-center justify-between border-b px-3.5 py-2" style={{ borderColor: 'rgba(255,255,255,0.10)' }}>
              <span className="inline-flex items-center gap-1.5 text-[10px] font-medium uppercase tracking-wider" style={{ color: '#8b93a4' }}>
                <Moon className="h-3 w-3" /> {t('theme.dark')}
              </span>
            </div>
            <div className="flex items-center gap-3 p-4">
              <BrandLogo
                size={32}
                themeOverride="dark"
                lightLogoUrl={lightPreview}
                darkLogoUrl={darkPreview}
                altOverride={previewName}
              />
              <div className="min-w-0">
                <div className="truncate text-sm font-semibold" style={{ color: '#f2f4f7' }}>
                  {previewName}
                </div>
                <div className="truncate text-[11px]" style={{ color: '#8b93a4' }}>
                  {previewSubtitle}
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>

      <ConfirmDialog
        open={confirmResetOpen}
        onOpenChange={setConfirmResetOpen}
        title={t('branding.resetConfirmTitle')}
        description={t('branding.resetConfirmDesc')}
        confirmLabel={t('branding.resetBtn')}
        loading={resetMut.isPending}
        onConfirm={() => resetMut.mutate()}
      />
    </div>
  );
}
