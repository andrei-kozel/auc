/**
 * Token names as data, for code that needs them (the /design-system page, charts, the wheel).
 * The values live in the CSS files next to this one (imported once in main.ts); read them at
 * runtime with cssVar().
 */

export const themes = ['dark', 'light'] as const
export type Theme = (typeof themes)[number]

export const palettes = ['sage', 'caesar', 'stratos'] as const
export type Palette = (typeof palettes)[number]

export const colorTokens = [
  { name: '--color-bg', label: 'Background' },
  { name: '--color-surface', label: 'Surface' },
  { name: '--color-surface-2', label: 'Surface 2' },
  { name: '--color-surface-3', label: 'Surface 3' },
  { name: '--color-border', label: 'Border' },
  { name: '--color-border-strong', label: 'Border strong' },
  { name: '--color-text', label: 'Text' },
  { name: '--color-text-2', label: 'Text muted' },
  { name: '--color-text-3', label: 'Text subtle' },
  { name: '--color-accent', label: 'Accent' },
  { name: '--color-accent-2', label: 'Accent 2' },
  { name: '--color-on-accent', label: 'On accent' },
  { name: '--color-accent-fg', label: 'Accent text' },
  { name: '--color-accent-soft', label: 'Accent soft' },
  { name: '--color-scrim', label: 'Scrim' },
] as const

export const statusTones = ['success', 'warning', 'danger', 'info'] as const
export type StatusTone = (typeof statusTones)[number]

export const lotTypes = ['games', 'movies', 'series', 'anime', 'videos', 'other'] as const
export type LotType = (typeof lotTypes)[number]

export const wheelSlots = [1, 2, 3, 4] as const

export const spacing = [
  '0-5',
  '1',
  '1-5',
  '2',
  '2-5',
  '3',
  '3-5',
  '4',
  '5',
  '6',
  '8',
  '10',
  '12',
  '16',
] as const

export const radii = ['xs', 'sm', 'control', 'md', 'inner', 'banner', 'lg', 'xl', 'pill'] as const

export const shadows = ['shadow-1', 'shadow-2'] as const

export const typeRoles = [
  { cls: 'a-text-timer', label: 'Timer · 92/700', sample: '12:47' },
  { cls: 'a-text-display', label: 'Display · 44/700', sample: 'Friday games night' },
  { cls: 'a-text-stat', label: 'Stat · 30/700', sample: '48 920 pts' },
  { cls: 'a-text-h1', label: 'H1 · 28/600', sample: 'Auction board' },
  { cls: 'a-text-h2', label: 'H2 · 18/600', sample: 'Incoming bids' },
  { cls: 'a-text-body', label: 'Body · 14/400', sample: 'elden ring pls, the DLC too' },
  { cls: 'a-text-small', label: 'Small · 13/500', sample: 'by viewer_one +4' },
  { cls: 'a-text-label', label: 'Label · 11/700', sample: 'Contributors' },
] as const

export const durations = ['fast', 'base', 'slow', 'shimmer', 'flash'] as const

/**
 * Breakpoints. CSS custom properties cannot be used inside @media, so these are the source
 * of truth for media queries in components (copy the number) and for matchMedia in code.
 * The design file has no media queries; it relies on flex-wrap. These are our choice.
 */
export const breakpoints = {
  /** Smallest supported phone width (moderator view, public pages, dashboard). */
  xs: 360,
  sm: 640,
  md: 768,
  lg: 1024,
  /** Content max width; the streamer board is designed at 1440. */
  xl: 1280,
} as const

/** Read a token's computed value from an element (defaults to <html>). */
export function cssVar(name: string, el: Element = document.documentElement): string {
  return getComputedStyle(el).getPropertyValue(name).trim()
}
