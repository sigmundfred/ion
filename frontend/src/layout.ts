import type { Widget } from './api'

const overlap = (a: Widget, b: Widget) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h

/** Pulls every tile up as far as it goes, keeping the reading order. */
export function compact(ws: Widget[]): Widget[] {
  const placed: Widget[] = []
  for (const w of [...ws].sort((a, b) => a.y - b.y || a.x - b.x)) {
    const c = { ...w }
    while (c.y > 0 && !placed.some((p) => overlap(p, { ...c, y: c.y - 1 }))) c.y--
    while (placed.some((p) => overlap(p, c))) c.y++
    placed.push(c)
  }
  return placed
}

/** Places `moved` where it was dropped: the other tiles flow around it (up
 * into the space it left, or down when it covers them), then everything is
 * pulled up. */
export function place(ws: Widget[], moved: Widget): Widget[] {
  const placed: Widget[] = [moved]
  for (const o of ws.filter((w) => w.id !== moved.id).sort((a, b) => a.y - b.y || a.x - b.x)) {
    const c = { ...o }
    while (c.y > 0 && !placed.some((p) => overlap(p, { ...c, y: c.y - 1 }))) c.y--
    while (placed.some((p) => overlap(p, c))) c.y++
    placed.push(c)
  }
  return compact(placed)
}
