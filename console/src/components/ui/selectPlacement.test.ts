import { describe, expect, it } from 'vitest';
import { selectPlacement } from './selectPlacement';

const screen = { left: 0, top: 0, width: 1000, height: 800 };
const trigger = { top: 700, bottom: 732, left: 245, width: 295 };

describe('searchable select positioning', () => {
  it('keeps a short menu directly below the field if it actually fits', () => {
    expect(selectPlacement(trigger, screen, 53)).toMatchObject({ anchor: 736, above: false, left: 245, width: 295 });
  });

  it('anchors the bottom of a menu just above its own field when needed', () => {
    expect(selectPlacement(trigger, screen, 120)).toMatchObject({ anchor: 696, above: true });
  });

  it('clamps width and height in a narrow mobile viewport with a keyboard', () => {
    const place = selectPlacement({ top: 190, bottom: 222, left: 190, width: 300 },
      { left: 72, top: 132, width: 207, height: 215 }, 600);
    expect(place).toEqual({ above: false, anchor: 226, left: 80, width: 191, maxHeight: 113 });
  });
});
