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

      /** The page scrolls under a fixed or sticky bar: only controls of one layer can collide. */
      function fixedLayer(el: Element): Element | null {
        for (let p: Element | null = el; p; p = p.parentElement) {
          if (['fixed', 'sticky'].includes(getComputedStyle(p).position)) return p
        }
        return null
      }

      /** The part that can be touched: a list, dialog or row of chips that scrolls hides the rest. */
      function visiblePart(el: Element, box: DOMRect) {
        let { top, right, bottom, left } = box
        for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
          if (getComputedStyle(p).overflowY === 'visible') continue
          const area = p.getBoundingClientRect()
          top = Math.max(top, area.top)
          bottom = Math.min(bottom, area.bottom)
          left = Math.max(left, area.left)
          right = Math.min(right, area.right)
        }
        return { top, right, bottom, left }
      }

      const boxes = targets.map((el) => {
        const card = stretchedOver(el)
        const box = (card ?? el).getBoundingClientRect()
        const part = visiblePart(card ?? el, box)
        return { el, stretched: card !== null, fixed: fixedLayer(el), box, part }
      })
      const badTargets: string[] = []
      const smallTargets: string[] = []
      for (const [i, { el, box, part, stretched, fixed }] of boxes.entries()) {
        if (inSentence(el)) continue
        const least = Math.min(box.width, box.height) + 0.05
        if (least < minimum) badTargets.push(`too small: ${describe(el)}`)
        else if (least < comfortable) smallTargets.push(describe(el))
        for (const other of boxes.slice(i + 1)) {
          // Other controls of the card lie above its stretched link on purpose.
          if (stretched || other.stretched || other.fixed !== fixed) continue
          if (other.el.contains(el) || el.contains(other.el)) continue
          const x = Math.min(part.right, other.part.right) - Math.max(part.left, other.part.left)
          const y = Math.min(part.bottom, other.part.bottom) - Math.max(part.top, other.part.top)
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
        // Said elsewhere too, and wraps out of sight as a whole when there is no room for it.
        if (parent.closest('[data-wraps-away]')) continue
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

/** The narrow windows where rows of buttons break first. */
export const phoneWidths = [320, 360, 390]

/**
 * Rows of buttons that broke by accident (UX-27): two in one line and the third under them, or two
 * lines of buttons that do not fill them. One line is fine, and so is a stack in which every
 * button has a full line. Chips are not buttons: a cloud of them may take several lines.
 */
export function brokenRows(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const button = 'button, a.a-button, label.a-button, [role="radio"], [role="tab"]'
    const dialogs = document.querySelectorAll('[aria-modal="true"], .a-popover__panel')
    const layer = dialogs[dialogs.length - 1] ?? document.body
    const shown = (el: Element) => {
      const box = el.getBoundingClientRect()
      return box.width > 1 && box.height > 1 && el.checkVisibility({ visibilityProperty: true })
    }
    /** The child itself, or the one button inside its popover or tooltip. */
    const isButton = (el: Element) =>
      !el.matches('.a-chip') &&
      !el.querySelector('.a-chip') &&
      (el.matches(button) ||
        (el.matches('.a-menu, .a-popover, .a-tooltip') && el.querySelectorAll(button).length === 1))

    const broken: string[] = []
    for (const row of new Set(
      [...layer.querySelectorAll(button)].flatMap((el) => {
        const wrapped = el.closest('.a-menu') ?? el.closest('.a-popover, .a-tooltip')
        return [el.parentElement, wrapped?.parentElement].filter((parent) => !!parent)
      }),
    )) {
      const style = getComputedStyle(row)
      // A column or a grid of tiles is laid out like that on purpose.
      if (
        /grid/.test(style.display) ||
        (/flex/.test(style.display) && /column/.test(style.flexDirection))
      )
        continue
      const buttons = [...row.children].filter((el) => shown(el) && isButton(el))
      if (buttons.length < 2) continue
      const lines: DOMRect[][] = []
      for (const box of buttons
        .map((el) => el.getBoundingClientRect())
        .sort((a, b) => a.top - b.top)) {
        const line = lines.find(([first]) => first && box.top < first.bottom - 1)
        if (line) line.push(box)
        else lines.push([box])
      }
      if (lines.length < 2) continue
      const room = row.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
      if (lines.every((line) => line.length === 1 && line[0]!.width >= room - 2)) continue
      const names = buttons.map((el) =>
        (el.getAttribute('aria-label') ?? el.textContent ?? '').trim().replace(/\s+/g, ' '),
      )
      broken.push(
        `${lines.map((line) => line.length).join('+')} in .${[...row.classList].join('.')}: ${names.join(' | ')}`,
      )
    }
    return broken
  })
}

/** No row of buttons breaks by accident at any phone width. Leaves the window at the last one. */
export async function expectWholeRows(page: Page): Promise<void> {
  const height = page.viewportSize()?.height ?? 740
  for (const width of phoneWidths) {
    await page.setViewportSize({ width, height })
    await settle(page)
    expect.soft(await brokenRows(page), `rows of buttons that break at ${width} px`).toEqual([])
  }
}
