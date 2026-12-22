type Box = Pick<DOMRectReadOnly, 'top' | 'bottom' | 'left' | 'width'>;
type Viewport = { left: number; top: number; width: number; height: number };
const INSET = 8;
const OFFSET = 4;
const MAX_HEIGHT = 286;

export function selectPlacement(trigger: Box, viewport: Viewport, desiredHeight: number) {
  const topEdge = viewport.top + INSET;
  const bottomEdge = viewport.top + viewport.height - INSET;
  const roomBelow = Math.max(0, bottomEdge - trigger.bottom - OFFSET);
  const roomAbove = Math.max(0, trigger.top - topEdge - OFFSET);
  const target = Math.min(MAX_HEIGHT, desiredHeight);
  const above = roomBelow < target && roomAbove > roomBelow;
  const width = Math.max(0, Math.min(Math.max(trigger.width, 220), viewport.width - 2 * INSET));
  return {
    anchor: above ? trigger.top - OFFSET : trigger.bottom + OFFSET,
    left: Math.max(viewport.left + INSET, Math.min(trigger.left, viewport.left + viewport.width - width - INSET)),
    width,
    maxHeight: Math.max(0, Math.min(MAX_HEIGHT, above ? roomAbove : roomBelow)),
    above,
  };
}
