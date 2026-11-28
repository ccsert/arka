import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { ARKA_MARK_PATHS, ArkaMark } from './ArkaMark';

describe('ArkaMark brand component', () => {
  it('renders frameless 64x64 Precision Vault Cobalt vector mark by default', () => {
    const html = renderToStaticMarkup(<ArkaMark />);
    expect(html).toContain('viewBox="0 0 64 64"');
    expect(html).toContain('width="24"');
    expect(html).toContain('height="24"');
    expect(html).toContain('aria-hidden="true"');
    expect(html).toContain('data-framed="false"');
    expect(ARKA_MARK_PATHS).toHaveLength(8);
    for (const facet of ARKA_MARK_PATHS) {
      expect(html).toContain(`fill="${facet.fill}"`);
      expect(html).toContain(`d="${facet.d}"`);
    }
  });

  it('supports custom size, className, framed Obsidian Slate badge, and accessible title', () => {
    const html = renderToStaticMarkup(
      <ArkaMark size={36} className="shrink-0" framed title="Arka Registry" />,
    );
    expect(html).toContain('viewBox="0 0 128 128"');
    expect(html).toContain('width="36"');
    expect(html).toContain('height="36"');
    expect(html).toContain('class="shrink-0"');
    expect(html).toContain('fill="#0B1120"');
    expect(html).toContain('stroke="#1E293B"');
    expect(html).toContain('role="img"');
    expect(html).toContain('aria-label="Arka Registry"');
    expect(html).toContain('data-framed="true"');
  });

  it('renders multiple instances safely with zero gradient/defs ID collisions', () => {
    const html = renderToStaticMarkup(
      <div>
        <ArkaMark size={16} />
        <ArkaMark size={32} framed />
      </div>,
    );
    expect(html).not.toContain('<defs');
    expect(html).not.toContain('url(#');
    const matches = html.match(/data-testid="arka-mark"/g) ?? [];
    expect(matches).toHaveLength(2);
  });
});
