/**
 * Icon set copied from the SVGs drawn in the design file (24×24 grid, 1.8 stroke, round caps).
 * Each icon is a list of shapes; AIcon renders them. Add new icons in the same style.
 */
export type IconShape =
  | { t: 'path'; d: string; fill?: true }
  | { t: 'circle'; cx: number; cy: number; r: number; fill?: true }
  | { t: 'rect'; x: number; y: number; w: number; h: number; rx: number; fill?: true }

const p = (d: string, fill?: true): IconShape => ({ t: 'path', d, fill })
const c = (cx: number, cy: number, r: number, fill?: true): IconShape => ({
  t: 'circle',
  cx,
  cy,
  r,
  fill,
})
const r = (x: number, y: number, w: number, h: number, rx: number, fill?: true): IconShape => ({
  t: 'rect',
  x,
  y,
  w,
  h,
  rx,
  fill,
})

export const icons = {
  'alert-triangle': [
    p('M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z'),
    p('M12 9v4M12 17h.01'),
  ],
  'arrow-right': [p('M5 12h14M13 6l6 6-6 6')],
  bell: [p('M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9'), p('M10.3 21a1.94 1.94 0 0 0 3.4 0')],
  book: [p('M4 19.5A2.5 2.5 0 0 1 6.5 17H20V3H6.5A2.5 2.5 0 0 0 4 5.5z'), p('M4 19.5V21h16')],
  calendar: [r(3, 5, 18, 16, 2), p('M16 3v4M8 3v4M3 10h18')],
  chart: [p('M3 3v18h18'), p('M7 16v-5M12 16V8M17 16v-8')],
  check: [p('M20 6 9 17l-5-5')],
  'chevron-down': [p('m6 9 6 6 6-6')],
  'chevron-left': [p('m15 6-6 6 6 6')],
  'chevron-right': [p('m9 6 6 6-6 6')],
  clock: [c(12, 12, 9), p('M12 7v5l3 2')],
  coins: [c(9, 9, 6), p('M18.1 10.4A6 6 0 1 1 10.4 18')],
  crown: [p('M3 7l4.5 4L12 4l4.5 7L21 7l-2 12H5z')],
  'external-link': [
    p('M14 4h6v6'),
    p('M20 4 10 14'),
    p('M19 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1h5'),
  ],
  'eye-off': [
    p('M2 2l20 20'),
    p('M6.7 6.7C3.9 8.5 2 12 2 12s3.5 7 10 7c1.9 0 3.6-.6 5-1.4'),
    p('M10 5.2c.6-.1 1.3-.2 2-.2 6.5 0 10 7 10 7a17 17 0 0 1-2.2 3.2'),
    p('M14.1 14.1a3 3 0 0 1-4.2-4.2'),
  ],
  flag: [p('M5 22V4'), p('M5 4h13l-2.5 4.5L18 13H5')],
  gavel: [
    p('m14 13-7.5 7.5a2.12 2.12 0 0 1-3-3L11 10'),
    p('m16 16 6-6'),
    p('m8 8 6-6'),
    p('m9 7 8 8'),
    p('m21 11-8-8'),
  ],
  globe: [c(12, 12, 9), p('M3 12h18M12 3a14 14 0 0 1 0 18M12 3a14 14 0 0 0 0 18')],
  grip: [
    c(9, 6, 1.2, true),
    c(15, 6, 1.2, true),
    c(9, 12, 1.2, true),
    c(15, 12, 1.2, true),
    c(9, 18, 1.2, true),
    c(15, 18, 1.2, true),
  ],
  help: [c(12, 12, 9), p('M9.2 9.2a2.9 2.9 0 0 1 5.6 1c0 1.9-2.8 2.7-2.8 2.7M12 17h.01')],
  info: [c(12, 12, 9), p('M12 16v-4M12 8h.01')],
  link: [
    p('M10 13a5 5 0 0 0 7.5.5l3-3a5 5 0 0 0-7-7l-1.7 1.7'),
    p('M14 11a5 5 0 0 0-7.5-.5l-3 3a5 5 0 0 0 7 7l1.7-1.7'),
  ],
  lock: [r(4, 11, 16, 10, 2), p('M8 11V7a4 4 0 0 1 8 0v4')],
  'log-out': [p('M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4'), p('M16 17l5-5-5-5'), p('M21 12H9')],
  message: [p('M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z')],
  minus: [p('M5 12h14')],
  more: [c(5, 12, 1.4, true), c(12, 12, 1.4, true), c(19, 12, 1.4, true)],
  moon: [p('M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z')],
  pause: [r(6, 4.5, 4, 15, 1, true), r(14, 4.5, 4, 15, 1, true)],
  pencil: [p('M12 20h9'), p('M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z')],
  pin: [p('M12 17v5'), p('M9 4h6l-1 6 3 4H7l3-4z')],
  play: [p('M7 4.5v15l12.5-7.5z', true)],
  plug: [p('M9 2v6M15 2v6'), p('M6 8h12v4a6 6 0 0 1-12 0z'), p('M12 18v4')],
  plus: [p('M12 5v14M5 12h14')],
  refresh: [
    p('M21 12a9 9 0 0 1-15.5 6.2L3 16'),
    p('M3 12a9 9 0 0 1 15.5-6.2L21 8'),
    p('M21 3v5h-5M3 21v-5h5'),
  ],
  reset: [p('M3 12a9 9 0 1 0 3-6.7L3 8'), p('M3 3v5h5')],
  search: [c(11, 11, 7), p('m20 20-3.5-3.5')],
  shield: [p('M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z')],
  shuffle: [p('M16 3h5v5M4 20 21 3M21 16v5h-5M15 15l6 6M4 4l5 5')],
  sliders: [
    p('M4 6h9M17 6h3M4 12h3M11 12h9M4 18h11M19 18h1'),
    c(15, 6, 2),
    c(9, 12, 2),
    c(17, 18, 2),
  ],
  sort: [p('M7 4v16M3.5 7.5 7 4l3.5 3.5'), p('M17 4v16M13.5 16.5 17 20l3.5-3.5')],
  sparkle: [
    p('M12 3l1.8 4.7 4.7 1.8-4.7 1.8L12 16l-1.8-4.7-4.7-1.8 4.7-1.8z'),
    p('M19 15l.8 2.2 2.2.8-2.2.8L19 21l-.8-2.2L16 18l2.2-.8z'),
  ],
  split: [p('M16 3h5v5'), p('M8 3H3v5'), p('M12 22v-8.3a4 4 0 0 0-1.2-2.9L3 3'), p('m15 9 6-6')],
  star: [p('m12 3 2.8 5.7 6.2.9-4.5 4.4 1 6.2L12 17.3 6.5 20.2l1-6.2L3 9.6l6.2-.9z')],
  sun: [
    c(12, 12, 4),
    p(
      'M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4',
    ),
  ],
  target: [c(12, 12, 9), c(12, 12, 2), p('M12 3v7M12 14v7M3 12h7M14 12h7')],
  trash: [
    p('M3 6h18'),
    p('M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6'),
    p('M10 11v6M14 11v6'),
    p('M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2'),
  ],
  trophy: [
    p('M8 21h8M12 17v4'),
    p('M7 4h10v5a5 5 0 0 1-10 0z'),
    p('M17 5h3v2a3 3 0 0 1-3 3M7 5H4v2a3 3 0 0 0 3 3'),
  ],
  tv: [r(2, 7, 20, 14, 2), p('m17 2-5 5-5-5')],
  undo: [p('M9 14 4 9l5-5'), p('M4 9h11a5 5 0 0 1 0 10h-3')],
  user: [c(12, 8, 4), p('M4 21v-1a6 6 0 0 1 6-6h4a6 6 0 0 1 6 6v1')],
  users: [
    p('M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2'),
    c(9, 7, 4),
    p('M22 21v-2a4 4 0 0 0-3-3.87'),
    p('M16 3.13a4 4 0 0 1 0 7.75'),
  ],
  'wifi-off': [
    p('M2 2l20 20'),
    p('M8.5 16.5a5 5 0 0 1 7 0'),
    p('M5 12.9a10 10 0 0 1 5.2-2.8'),
    p('M19 12.9a10 10 0 0 0-2.2-1.6'),
    p('M2 8.8a15 15 0 0 1 4.2-2.6'),
    p('M22 8.8A15 15 0 0 0 11 5'),
    p('M12 20h.01'),
  ],
  x: [p('M18 6 6 18M6 6l12 12')],
} satisfies Record<string, IconShape[]>

export type IconName = keyof typeof icons

export const iconNames = Object.keys(icons) as IconName[]
