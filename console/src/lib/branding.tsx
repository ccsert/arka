import { createContext, useContext, useEffect, useMemo, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { getSystemBranding } from '../client/sdk.gen';
import type { SystemBranding } from '../client/types.gen';
import { unwrap } from './api';
import { useTheme } from './theme';

const BRANDING_CACHE_KEY = 'arka_branding_cache';

export const DEFAULT_BRANDING: SystemBranding = {
  siteName: 'Arka',
  subtitle: '',
  hasLightLogo: false,
  hasDarkLogo: false,
  isCustom: false,
};

function readCachedBranding(): SystemBranding | undefined {
  try {
    const raw = localStorage.getItem(BRANDING_CACHE_KEY);
    if (!raw) return undefined;
    const parsed = JSON.parse(raw) as Partial<SystemBranding>;
    if (typeof parsed.siteName !== 'string') return undefined;
    return {
      siteName: parsed.siteName || 'Arka',
      subtitle: typeof parsed.subtitle === 'string' ? parsed.subtitle : '',
      lightLogoDataUrl: typeof parsed.lightLogoDataUrl === 'string' ? parsed.lightLogoDataUrl : undefined,
      darkLogoDataUrl: typeof parsed.darkLogoDataUrl === 'string' ? parsed.darkLogoDataUrl : undefined,
      hasLightLogo: Boolean(parsed.hasLightLogo),
      hasDarkLogo: Boolean(parsed.hasDarkLogo),
      isCustom: Boolean(parsed.isCustom),
      updatedAt: typeof parsed.updatedAt === 'string' ? parsed.updatedAt : undefined,
    };
  } catch {
    return undefined;
  }
}

function writeCachedBranding(branding: SystemBranding): void {
  try {
    localStorage.setItem(BRANDING_CACHE_KEY, JSON.stringify(branding));
  } catch {
    // Ignore storage quota or private-mode errors
  }
}

interface BrandingContextValue {
  branding: SystemBranding;
  isLoading: boolean;
}

const BrandingContext = createContext<BrandingContextValue>({
  branding: DEFAULT_BRANDING,
  isLoading: false,
});

export function BrandingProvider({ children }: { children: ReactNode }) {
  const { resolved } = useTheme();
  const cached = useMemo(() => readCachedBranding(), []);

  const query = useQuery({
    queryKey: ['system', 'branding'],
    staleTime: 5 * 60_000,
    retry: false,
    initialData: cached,
    queryFn: async () => unwrap(await getSystemBranding()),
  });

  const branding = query.data ?? DEFAULT_BRANDING;

  useEffect(() => {
    if (query.data) {
      writeCachedBranding(query.data);
    }
  }, [query.data]);

  useEffect(() => {
    const titleSuffix = branding.subtitle || 'Cloud-Native Artifact Registry';
    document.title = `${branding.siteName} — ${titleSuffix}`;

    const activeLogo =
      resolved === 'dark'
        ? branding.darkLogoDataUrl || branding.lightLogoDataUrl
        : branding.lightLogoDataUrl || branding.darkLogoDataUrl;

    const iconEl = document.querySelector<HTMLLinkElement>('link[rel="icon"]');
    if (iconEl) {
      iconEl.href = activeLogo || '/favicon.svg';
    }
  }, [branding, resolved]);

  const value = useMemo<BrandingContextValue>(
    () => ({ branding, isLoading: query.isLoading }),
    [branding, query.isLoading],
  );

  return <BrandingContext.Provider value={value}>{children}</BrandingContext.Provider>;
}

export function useBranding(): BrandingContextValue {
  return useContext(BrandingContext);
}
