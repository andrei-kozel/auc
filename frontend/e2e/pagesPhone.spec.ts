/**
 * The other pages on a phone: the dashboard's numbers and the history's auctions are on the first
 * screen (PG-11, PG-12), Save is in sight in Permissions (PG-07), an unknown address says so
 * (PG-15), an invite is what the login page speaks of (PG-14), and no field makes an iPhone zoom
 * in (PG-05).
 */
import { expect, test, type Page } from '@playwright/test'
import type { AuctionSummary } from '@/shared/api/contract'
import {
  handle,
  historyRoutes,
  moderatorRoutes,
  privacyRoutes,
  publicRoutes,
  serverTime,
  settingsRoutes,
  signedInRoutes,
} from './fixtures'
import { expectGoodLayout, expectWholeRows, measureLayout, settle } from './layoutChecks'
import { mockApi, mockRealtime, type ApiRoutes } from './mockApi'

const byData = (name: string) => `[data-test="${name}"]`

const phones = [
  { width: 390, height: 659 },
  { width: 320, height: 640 },
]

async function open(page: Page, path: string, routes: ApiRoutes, ready: string) {
  await mockApi(page, routes)
  await mockRealtime(page, serverTime)
  await page.goto(path)
  await expect(page.locator(ready).first()).toBeVisible()
  await settle(page)
}

const ended = (id: string, change: Partial<AuctionSummary> = {}): AuctionSummary => ({
  id,
  name: 'Большой новогодний аукцион: игры, в которые мы так и не поиграли',
  type: 'games',
  typeLabel: '',
  status: 'ended',
  createdAt: '2026-12-30T19:00:00Z',
  endedAt: '2026-12-30T21:00:00Z',
  winner: { lotId: 'l1', lotName: 'Hollow Knight', total: 9000, effective: 9000, method: 'topBid' },
  lotCount: 3,
  bidCount: 12,
  total: 15_000,
  ...change,
})
const listRoutes: ApiRoutes = {
  ...historyRoutes,
  'GET /api/v1/auctions': {
    items: [ended('a1', { hidden: true }), ended('a2', { winner: undefined }), ended('a3')],
  },
}

const top = async (page: Page, selector: string) =>
  (await page.locator(selector).first().boundingBox())!.y

/** Where the screen ends for a page with the fixed menu at the bottom. */
const menuTop = (page: Page) =>
  page.evaluate(() => {
    const menus = [...document.querySelectorAll('nav')].map((nav) => nav.getBoundingClientRect())
    return Math.min(innerHeight, ...menus.filter((m) => m.bottom >= innerHeight).map((m) => m.top))
  })

for (const viewport of phones) {
  const at = `${viewport.width}x${viewport.height}`

  test(`${at}: the dashboard's numbers come first`, async ({ page }) => {
    await page.setViewportSize(viewport)
    await open(page, '/dashboard', signedInRoutes, byData('kpi-auctions'))
    expect(await top(page, byData('dashboard-kpis'))).toBeLessThanOrEqual(170)
    const { auctions, viewers, points } = await page.evaluate(() => {
      const box = (name: string) =>
        document.querySelector(`[data-test="${name}"]`)!.getBoundingClientRect()
      return {
        auctions: box('kpi-auctions').bottom,
        viewers: box('kpi-viewers').bottom,
        points: box('kpi-points').bottom,
      }
    })
    expect(viewers).toBe(auctions)
    expect(points).toBeLessThanOrEqual(await menuTop(page))
    // The period in force is in sight, and the type's name is not cut.
    await expect(
      page.locator(`${byData('dashboard-preset')} [aria-pressed="true"]`),
    ).toBeInViewport({ ratio: 1 })
    const type = await page
      .locator(`select${byData('dashboard-type')}`)
      .evaluate((el: HTMLSelectElement) => {
        const probe = el.cloneNode(true) as HTMLSelectElement
        probe.style.width = 'auto'
        el.after(probe)
        const natural = probe.getBoundingClientRect().width
        probe.remove()
        return { width: el.getBoundingClientRect().width, natural }
      })
    expect(type.width).toBeGreaterThanOrEqual(type.natural - 1)
    await expectWholeRows(page)
    await expect(page.locator(byData('viewer-search'))).toBeVisible()
  })

  test(`${at}: history is a list of rows`, async ({ page }) => {
    await page.setViewportSize(viewport)
    await open(page, '/history', listRoutes, byData('history-item'))
    expect(await top(page, byData('history-item'))).toBeLessThanOrEqual(160)
    const more = page.locator(byData('history-more-actions')).first()
    const box = (await more.boundingBox())!
    expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44)
    await more.click()
    await expect(page.locator(byData('history-menu-hide'))).toBeInViewport({ ratio: 1 })
    await page.keyboard.press('Escape')
    await expect(more).toBeFocused()
  })
}

for (const viewport of [...phones, { width: 360, height: 360 }]) {
  test(`${viewport.width}x${viewport.height}: Save is in sight in Permissions`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize(viewport)
    await open(page, '/settings#moderators', settingsRoutes, byData('moderator-edit'))
    await page.locator(byData('moderator-edit')).first().click()
    const dialog = page.getByRole('dialog')
    const save = dialog.locator(byData('editor-save'))
    await expect(save).toBeInViewport({ ratio: 1 })
    await expect(dialog.locator(byData('editor-cancel'))).toBeInViewport({ ratio: 1 })
    await settle(page)
    await page.screenshot({ path: testInfo.outputPath('permissions.png') })

    // Everything off: why Save is off is in sight too, and the permissions can still be reached.
    const on = dialog.locator('[role="switch"][aria-checked="true"]')
    while ((await on.count()) > 0) await on.first().click()
    await expect(dialog.locator(byData('editor-none'))).toBeInViewport({ ratio: 1 })
    await expect(save).toBeInViewport({ ratio: 1 })
    await page.screenshot({ path: testInfo.outputPath('permissions-none.png') })
    const last = dialog.getByRole('switch').last()
    await last.scrollIntoViewIfNeeded()
    await expect(last).toBeInViewport({ ratio: 1 })
    await last.click()
    await expect(save).toBeEnabled()
  })
}

test('an unknown address says so, and asks nobody to log in', async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 640 })
  await open(page, '/no/such/page', {}, byData('not-found'))
  await expect(page).toHaveURL(/\/no\/such\/page$/)
  await expect(page.locator(byData('not-found-start'))).toHaveAttribute('href', '/')
  expectGoodLayout(await measureLayout(page, 360), 360)
})

test('a dead invite has the logo and a way on', async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 640 })
  await open(page, '/invite', {}, byData('invite-invalid'))
  await expect(page.locator('.a-logo')).toBeVisible()
  await expect(page.locator(byData('invite-start'))).toHaveAttribute('href', '/')
  expectGoodLayout(await measureLayout(page, 360), 360)
})

test.describe('on a touch screen', () => {
  test.use({ hasTouch: true, isMobile: true, viewport: { width: 390, height: 659 } })

  const pages: [string, ApiRoutes, string][] = [
    ['/dashboard', signedInRoutes, byData('kpi-auctions')],
    [`/@${handle}`, publicRoutes, byData('public-auction')],
    ['/privacy', privacyRoutes, 'form'],
    // Every section is on the page, one of them shown.
    ['/settings#timer', settingsRoutes, byData('settings-initial')],
    [`/mod/${handle}/dashboard`, moderatorRoutes, byData('kpi-auctions')],
  ]
  for (const [path, routes, ready] of pages) {
    test(`${path}: no field has text under 16 px`, async ({ page }) => {
      await open(page, path, routes, ready)
      const fields = await page
        .locator(
          'input:not([type=checkbox], [type=radio], [type=range], [type=color]), select, textarea',
        )
        .evaluateAll((all) =>
          all.map((el) => [el.outerHTML.slice(0, 80), parseFloat(getComputedStyle(el).fontSize)]),
        )
      expect(fields.length).toBeGreaterThan(0)
      expect(fields.filter(([, size]) => Number(size) < 16)).toEqual([])
    })
  }
})
