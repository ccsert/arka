import { useBranding } from '../../lib/branding';
import { useTheme } from '../../lib/theme';
import { ArkaMark } from './ArkaMark';

export interface BrandLogoProps {
  size?: number;
  className?: string;
  /** Optional explicit override used for live dual-theme preview cards. */
  themeOverride?: 'light' | 'dark';
  lightLogoUrl?: string;
  darkLogoUrl?: string;
  altOverride?: string;
}

export function BrandLogo({
  size = 24,
  className = '',
  themeOverride,
  lightLogoUrl,
  darkLogoUrl,
  altOverride,
}: BrandLogoProps) {
  const { branding } = useBranding();
  const { resolved } = useTheme();
  const mode = themeOverride ?? resolved;

  const lightSrc = lightLogoUrl !== undefined ? lightLogoUrl : branding.lightLogoDataUrl;
  const darkSrc = darkLogoUrl !== undefined ? darkLogoUrl : branding.darkLogoDataUrl;
  const src = mode === 'dark' ? darkSrc || lightSrc : lightSrc || darkSrc;

  if (src) {
    return (
      <img
        src={src}
        alt={altOverride ?? branding.siteName}
        width={size}
        height={size}
        className={`shrink-0 rounded object-contain ${className}`}
        style={{ width: size, height: size }}
      />
    );
  }

  return <ArkaMark size={size} className={className} />;
}
