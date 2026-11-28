export interface ArkaMarkProps {
  /** Pixel width & height of the mark (defaults to 24). */
  size?: number;
  /** Optional CSS classes applied to the root SVG element. */
  className?: string;
  /** Render inside the rounded Obsidian Slate (#0B1120) app icon frame matching arka-icon.svg. */
  framed?: boolean;
  /** Optional accessible label; when omitted, the mark is decorative (aria-hidden). */
  title?: string;
}

/**
 * Canonical Precision Vault Cobalt vector geometry shared verbatim with
 * `docs/assets/brand/arka-mark.svg` and `docs/assets/brand/arka-icon.svg`.
 */
export const ARKA_MARK_PATHS = [
  { fill: '#3B82F6', d: 'M32 4L56.25 18L45.86 24L21.61 10Z' },
  { fill: '#2563EB', d: 'M19.21 11.39L29.6 17.39L18.14 24V37.5Q18.14 43.2 14.5 49.9L7.75 46V18Z' },
  { fill: '#1D4ED8', d: 'M32 48V60L16.8 51.23Q19.6 46.8 21.1 41.71Z' },
  { fill: '#38BDF8', d: 'M56.25 18V46L49.5 49.9Q45.86 43.2 45.86 37.5V24Z' },
  { fill: '#0EA5E9', d: 'M32 48L42.9 41.71Q44.4 46.8 47.2 51.23L32 60Z' },
  { fill: '#38BDF8', d: 'M32 21.5L40.19 26.23L32 30.96L23.81 26.23Z' },
  { fill: '#2563EB', d: 'M22.91 27.79L31.1 32.52V41.98L22.91 37.25Z' },
  { fill: '#0EA5E9', d: 'M32.9 32.52L41.09 27.79V37.25L32.9 41.98Z' },
] as const;

/**
 * Arka Hexagonal Vault Brand Mark — crisp pure-vector mark from 16px to 512px
 * across both Light and Dark Console themes with zero gradient ID collisions.
 */
export function ArkaMark({
  size = 24,
  className,
  framed = false,
  title,
}: ArkaMarkProps) {
  const a11yProps = title
    ? { role: 'img' as const, 'aria-label': title }
    : { 'aria-hidden': true as const };

  if (framed) {
    return (
      <svg
        xmlns="http://www.w3.org/2000/svg"
        viewBox="0 0 128 128"
        width={size}
        height={size}
        fill="none"
        className={className}
        data-testid="arka-mark"
        data-framed="true"
        {...a11yProps}
      >
        <rect
          x="0.5"
          y="0.5"
          width="127"
          height="127"
          rx="28"
          fill="#0B1120"
          stroke="#1E293B"
          strokeWidth="1"
        />
        <g transform="translate(6 6) scale(1.8125)">
          {ARKA_MARK_PATHS.map((facet, idx) => (
            <path key={idx} fill={facet.fill} d={facet.d} />
          ))}
        </g>
      </svg>
    );
  }

  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 64 64"
      width={size}
      height={size}
      fill="none"
      className={className}
      data-testid="arka-mark"
      data-framed="false"
      {...a11yProps}
    >
      {ARKA_MARK_PATHS.map((facet, idx) => (
        <path key={idx} fill={facet.fill} d={facet.d} />
      ))}
    </svg>
  );
}
