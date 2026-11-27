import { Box, FolderArchive } from 'lucide-react';
import {
  siAlpinelinux,
  siAnaconda,
  siAnsible,
  siApachemaven,
  siCocoapods,
  siComposer,
  siConan,
  siDart,
  siDebian,
  siDocker,
  siElixir,
  siGitlfs,
  siGo,
  siHarmonyos,
  siHelm,
  siHuggingface,
  siNpm,
  siNuget,
  siPypi,
  siR,
  siRedhat,
  siRubygems,
  siRust,
  siSwift,
  siTerraform,
  type SimpleIcon,
} from 'simple-icons';
import { useI18n } from '../../lib/i18n';
import { useTheme } from '../../lib/theme';

interface BrandEntry {
  icon: SimpleIcon;
  lightColor: string;
  darkColor: string;
}

const BRAND_ICONS: Record<string, BrandEntry> = {
  maven: { icon: siApachemaven, lightColor: `#${siApachemaven.hex}`, darkColor: '#e04f67' },
  npm: { icon: siNpm, lightColor: `#${siNpm.hex}`, darkColor: '#ef5350' },
  pypi: { icon: siPypi, lightColor: `#${siPypi.hex}`, darkColor: '#5fa2dc' },
  oci: { icon: siDocker, lightColor: `#${siDocker.hex}`, darkColor: '#38bdf8' },
  docker: { icon: siDocker, lightColor: `#${siDocker.hex}`, darkColor: '#38bdf8' },
  go: { icon: siGo, lightColor: `#${siGo.hex}`, darkColor: '#29c7ea' },
  cargo: { icon: siRust, lightColor: '#b7410e', darkColor: '#dea584' },
  apt: { icon: siDebian, lightColor: `#${siDebian.hex}`, darkColor: '#e0526b' },
  rpm: { icon: siRedhat, lightColor: `#${siRedhat.hex}`, darkColor: '#f87171' },
  yum: { icon: siRedhat, lightColor: `#${siRedhat.hex}`, darkColor: '#f87171' },
  helm: { icon: siHelm, lightColor: `#${siHelm.hex}`, darkColor: '#6d82ff' },
  nuget: { icon: siNuget, lightColor: `#${siNuget.hex}`, darkColor: '#3b9eff' },
  composer: { icon: siComposer, lightColor: `#${siComposer.hex}`, darkColor: '#d49a6a' },
  rubygems: { icon: siRubygems, lightColor: `#${siRubygems.hex}`, darkColor: '#f27059' },
  huggingface: { icon: siHuggingface, lightColor: '#d97706', darkColor: `#${siHuggingface.hex}` },
  conan: { icon: siConan, lightColor: `#${siConan.hex}`, darkColor: '#7bb3eb' },
  alpine: { icon: siAlpinelinux, lightColor: `#${siAlpinelinux.hex}`, darkColor: '#38bdf8' },
  conda: { icon: siAnaconda, lightColor: '#2f855a', darkColor: `#${siAnaconda.hex}` },
  terraform: { icon: siTerraform, lightColor: `#${siTerraform.hex}`, darkColor: '#a78bfa' },
  ohpm: { icon: siHarmonyos, lightColor: '#111827', darkColor: '#e5e7eb' },
  gitlfs: { icon: siGitlfs, lightColor: '#c2410c', darkColor: '#fb923c' },
  pub: { icon: siDart, lightColor: `#${siDart.hex}`, darkColor: '#38bdf8' },
  swift: { icon: siSwift, lightColor: `#${siSwift.hex}`, darkColor: '#fb7185' },
  cocoapods: { icon: siCocoapods, lightColor: `#${siCocoapods.hex}`, darkColor: '#f87171' },
  cran: { icon: siR, lightColor: `#${siR.hex}`, darkColor: '#60a5fa' },
  ansible: { icon: siAnsible, lightColor: '#111827', darkColor: '#f3f4f6' },
  hex: { icon: siElixir, lightColor: `#${siElixir.hex}`, darkColor: '#c084fc' },
};

/**
 * Official brand vector marks from simple-icons (tree-shaken), with theme-aware contrast
 * and optional Precision Vault framed micro-container (24px / 28px / 32px) for optical centering.
 */
export function FormatIcon({
  format,
  size = 'md',
  framed = false,
  monochrome = false,
}: {
  format: string;
  size?: 'sm' | 'md' | 'lg';
  framed?: boolean;
  monochrome?: boolean;
}) {
  const { resolved } = useTheme();
  const key = format.toLowerCase();
  const svgCls = framed
    ? size === 'sm'
      ? 'h-3.5 w-3.5'
      : size === 'lg'
        ? 'h-4.5 w-4.5'
        : 'h-4 w-4'
    : size === 'sm'
      ? 'h-3.5 w-3.5'
      : size === 'lg'
        ? 'h-5 w-5'
        : 'h-4 w-4';
  const frameCls =
    size === 'sm'
      ? 'h-6 w-6 rounded-[6px]'
      : size === 'lg'
        ? 'h-8 w-8 rounded-[7px]'
        : 'h-7 w-7 rounded-[6px]';
  const entry = BRAND_ICONS[key];

  const renderInner = () => {
    if (entry) {
      const fill = monochrome
        ? 'currentColor'
        : resolved === 'dark'
          ? entry.darkColor
          : entry.lightColor;
      return (
        <span
          className="inline-flex shrink-0 items-center justify-center"
          title={entry.icon.title}
          style={{ color: fill }}
        >
          <svg viewBox="0 0 24 24" className={svgCls} fill="currentColor" aria-hidden="true">
            <path d={entry.icon.path} />
          </svg>
        </span>
      );
    }

    if (key === 'raw') {
      return (
        <span
          className="inline-flex shrink-0 items-center justify-center"
          style={{ color: monochrome ? 'currentColor' : 'var(--status-success-text)' }}
        >
          <FolderArchive className={svgCls} />
        </span>
      );
    }

    return (
      <span
        className="inline-flex shrink-0 items-center justify-center"
        style={{ color: monochrome ? 'currentColor' : 'var(--accent)' }}
      >
        <Box className={svgCls} />
      </span>
    );
  };

  if (!framed) {
    return renderInner();
  }

  return (
    <span
      className={`inline-flex shrink-0 items-center justify-center border ${frameCls}`}
      style={{
        backgroundColor: 'var(--bg-subtle)',
        borderColor: 'var(--border-subtle)',
      }}
    >
      {renderInner()}
    </span>
  );
}

/**
 * Quiet dot + label indicator (Linear style).
 */
export function RepoTypeBadge({ type }: { type: string }) {
  const { t } = useI18n();
  const dotColor =
    type === 'hosted'
      ? 'var(--status-success-base)'
      : type === 'proxy'
        ? 'var(--status-warning-base)'
        : 'var(--accent)';
  const label =
    type === 'hosted'
      ? t('common.hosted')
      : type === 'proxy'
        ? t('common.proxy')
        : t('common.group');

  return (
    <span
      className="inline-flex items-center gap-1.5 text-xs font-medium"
      style={{ color: 'var(--text-secondary)' }}
    >
      <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: dotColor }} />
      {label}
    </span>
  );
}

export function AccessBadge({ anonymousRead }: { anonymousRead: boolean }) {
  const { t } = useI18n();
  return (
    <span
      className="inline-flex items-center gap-1.5 rounded border px-1.5 py-0.5 text-[11px] font-medium"
      style={{
        borderColor: 'var(--border-subtle)',
        backgroundColor: 'var(--bg-subtle)',
        color: anonymousRead ? 'var(--text-primary)' : 'var(--text-muted)',
      }}
    >
      <span
        className="h-1.5 w-1.5 rounded-full"
        style={{ backgroundColor: anonymousRead ? 'var(--status-info-base)' : 'var(--text-muted)' }}
      />
      {anonymousRead ? t('common.public') : t('common.private')}
    </span>
  );
}
