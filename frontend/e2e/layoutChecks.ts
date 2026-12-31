import { expect, type Page } from '@playwright/test'

/** Elements whose text must be readable in full, not even shortened with an ellipsis. */
export const truncationCheck = '[data-testid="truncation-check"]'

/** Comfortable touch size, and the least WCAG 2.2 "Target Size (Minimum)" allows (px). */
const comfortable = 44
const minimum = 24

export interface LayoutReport {
  scrollWidth: number
  viewport: number
  /** What sticks out to the right, when something does. */
  overflowing: string[]
  /** Vertical scroll areas (dialog bodies) that also scroll sideways. */
  sidewaysAreas: string[]
  /** Controls that are too small to tap, or overlap another one. */
  badTargets: string[]
  /** Controls between 24 and 44 px: allowed, listed in the report attached to the test. */
  smallTargets: string[]
  clipped: string[]
  truncated: string[]
  truncationChecks: number
}

/** Waits for fonts and for whatever is still moving in (a dialog fades in from invisible). */
export async function settle(page: Page): Promise<void> {
  await page.evaluate(async () => {
    const frame = () => new Promise((resolve) => requestAnimationFrame(resolve))
    await frame()
    await frame()
    await Promise.all(document.getAnimations().map((a) => a.finished.catch(() => {})))
    await document.fonts.ready
    await frame()
  })
}

/** Measures the page as it is shown now. */
export function measureLayout(page: Page, width: number): Promise<LayoutReport> {
  return page.evaluate(
    ({ comfortable, minimum, truncationCheck, width }) => {
      const root = document.documentElement
      // An open dialog or popover covers the page: only its own controls count.
      const dialogs = document.querySelectorAll('[aria-modal="true"], .a-popover__panel')
      const layer = dialogs[dialogs.length - 1] ?? document.body

      function shown(el: Element): boolean {
        if (!el.checkVisibility({ opacityProperty: true, visibilityProperty: true })) return false
        // Screen-reader-only elements are 1 px boxes.
        const box = el.getBoundingClientRect()
        return box.width > 1 && box.height > 1
      }

      function describe(el: Element): string {
        const text = (el.getAttribute('aria-label') ?? el.textContent ?? '').trim()
        const name = text.replace(/\s+/g, ' ').slice(0, 50)
        const classes = [...el.classList].map((c) => `.${c}`).join('')
        const { width, height } = el.getBoundingClientRect()
        const size = `${Math.round(width * 10) / 10}×${Math.round(height * 10) / 10}`
        return `${el.tagName.toLowerCase()}${classes} "${name}" ${size}`
      }

      /** In a box that scrolls sideways (a wide table) or cuts: it does not widen the page. */
      function contained(el: Element): boolean {
        for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
          if (getComputedStyle(p).overflowX !== 'visible') return true
        }
        return false
      }

      const all = [...document.body.querySelectorAll('*')].filter(shown)

      const overflowing = all
        .filter((el) => el.getBoundingClientRect().right > width + 0.5 && !contained(el))
        .map(describe)

      const sidewaysAreas = all
        .filter((el) => el.matches('.a-scroll') && el.scrollWidth > el.clientWidth)
        .map(describe)

      // ── Touch targets ──
      // A checkbox or radio is tapped through its label.
      const selector =
        'a[href], button, summary, select, input[type="checkbox"], input[type="radio"], ' +
        '[role="button"], [role="tab"], [role="switch"], [role="radio"], [role="link"]'
      const targets = [
        ...new Set(
          [...layer.querySelectorAll(selector)].map((el) =>
            el instanceof HTMLInputElement ? (el.labels?.[0] ?? el) : el,
          ),
        ),
      ].filter(shown)

      /** WCAG's exception: a link inside a sentence has the height of its line. */
      function inSentence(el: Element): boolean {
        if (el.tagName !== 'A' || getComputedStyle(el).display !== 'inline') return false
        return [...(el.parentElement?.childNodes ?? [])].some(
          (node) => node.nodeType === Node.TEXT_NODE && (node.textContent ?? '').trim().length > 1,
        )
      }

      /** A link stretched over its card with `::after { inset: 0 }`: the card is the target. */
      function stretchedOver(el: Element): Element | null {
        const after = getComputedStyle(el, '::after')
        if (after.content === 'none' || after.position !== 'absolute') return null
        const { top, right, bottom, left } = after
        if ([top, right, bottom, left].some((side) => side !== '0px')) return null
        return el instanceof HTMLElement ? el.offsetParent : null
      }

      /** The page scrolls under a fixed bar: only controls of the same layer can collide. */
      function fixedLayer(el: Element): Element | null {
        for (let p: Element | null = el; p; p = p.parentElement) {
          if (getComputedStyle(p).position === 'fixed') return p
        }
        return null
      }

      const boxes = targets.map((el) => {
        const card = stretchedOver(el)
        const box = (card ?? el).getBoundingClientRect()
        return { el, stretched: card !== null, fixed: fixedLayer(el), box }
      })
      const badTargets: string[] = []
      const smallTargets: string[] = []
      for (const [i, { el, box, stretched, fixed }] of boxes.entries()) {
        if (inSentence(el)) continue
        const least = Math.min(box.width, box.height) + 0.05
        if (least < minimum) badTargets.push(`too small: ${describe(el)}`)
        else if (least < comfortable) smallTargets.push(describe(el))
        for (const other of boxes.slice(i + 1)) {
          // Other controls of the card lie above its stretched link on purpose.
          if (stretched || other.stretched || other.fixed !== fixed) continue
          if (other.el.contains(el) || el.contains(other.el)) continue
          const x = Math.min(box.right, other.box.right) - Math.max(box.left, other.box.left)
          const y = Math.min(box.bottom, other.box.bottom) - Math.max(box.top, other.box.top)
          if (x > 1 && y > 1) badTargets.push(`overlap: ${describe(el)} and ${describe(other.el)}`)
        }
      }

      // ── Text cut off by a box that hides its overflow without showing an ellipsis ──
      const clipped = new Set<string>()
      const texts = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
      while (texts.nextNode()) {
        const node = texts.currentNode
        const parent = node.parentElement
        if (!parent || !(node.textContent ?? '').trim() || !shown(parent)) continue
        if (parent.closest('.a-visually-hidden, option, script, style')) continue
        const range = document.createRange()
        range.selectNodeContents(node)
        const text = range.getBoundingClientRect()
        for (let p: Element | null = parent; p && p !== document.body; p = p.parentElement) {
          const style = getComputedStyle(p)
          if (['auto', 'scroll'].includes(style.overflowX)) break
          // Shortened on purpose. Only blocks draw the ellipsis: a flex box just cuts the text.
          const ellipsis = style.textOverflow === 'ellipsis' && !/flex|grid/.test(style.display)
          if (ellipsis || style.webkitLineClamp !== 'none') break
          const box = p.getBoundingClientRect()
          const hidesX = ['hidden', 'clip'].includes(style.overflowX)
          const hidesY = ['hidden', 'clip'].includes(style.overflowY)
          if (
            (hidesX && (text.right > box.right + 1 || text.left < box.left - 1)) ||
            (hidesY && (text.bottom > box.bottom + 1 || text.top < box.top - 1))
          ) {
            clipped.add(`${describe(parent)} by ${describe(p)}`)
          }
        }
      }

      const checks = [...document.querySelectorAll(truncationCheck)].filter(shown)
      return {
        scrollWidth: root.scrollWidth,
        viewport: window.innerWidth,
        overflowing,
        sidewaysAreas,
        badTargets,
        smallTargets,
        clipped: [...clipped],
        // An inline box has no scrollWidth: a mark on one would check nothing.
        truncated: checks
          .filter(
            (el) => el.scrollWidth > el.clientWidth || getComputedStyle(el).display === 'inline',
          )
          .map(describe),
        truncationChecks: checks.length,
      }
    },
    { comfortable, minimum, truncationCheck, width },
  )
}

/** The assertions of m5-design §10.2 for the page as it is shown now. */
export function expectGoodLayout(report: LayoutReport, width: number): void {
  expect.soft(report.viewport, 'the page is laid out at the phone width').toBe(width)
  expect
    .soft(
      report.scrollWidth,
      `no sideways scroll; too wide:\n${report.overflowing.join('\n') || '(nothing found)'}`,
    )
    .toBeLessThanOrEqual(width)
  expect.soft(report.sidewaysAreas, 'dialogs that scroll sideways').toEqual([])
  expect.soft(report.badTargets, 'touch targets ≥ 24 px that do not overlap').toEqual([])
  expect.soft(report.clipped, 'text cut off by its container').toEqual([])
  expect.soft(report.truncationChecks, `the page marks ${truncationCheck}`).toBeGreaterThan(0)
  expect.soft(report.truncated, 'shortened text that must be readable in full').toEqual([])
}
