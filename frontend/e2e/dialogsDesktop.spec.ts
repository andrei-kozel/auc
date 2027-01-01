/**
 * What opens over the board on a wide screen (DT-09, DT-13, DT-15, DT-23): messages and the log lie
 * over the lots, never over the timer and the bids; Import and Saves have a desktop's shape.
 */
import { expect, test, type Page } from '@playwright/test'
import { boardAuctionId, boardRoutes, boardState, serverTime } from './fixtures'
import type { LogEntry } from '@/shared/api/generated/dto'
import { settle } from './layoutChecks'
import { mockApi, mockRealtime } from './mockApi'

test.use({ isMobile: false, hasTouch: false, deviceScaleFactor: 1 })

const byData = (name: string) => `[data-test="${name}"]`
const dialog = (page: Page) => page.locator('[role="dialog"]').last()

const save = (kind: string, i: number) => ({
  id: `s-${i}`,
  kind,
  name: 'Friday night games',
  auctionType: 'games',
  typeLabel: '',
  lotCount: 12,
  total: 44_972,
  createdAt: new Date(serverTime).toISOString(),
  updatedAt: new Date(serverTime).toISOString(),
})

async function open(page: Page, width: number, height = 850) {
  await page.setViewportSize({ width, height })
  await mockApi(page, {
    ...boardRoutes,
    'GET /api/v1/saves': { items: ['named', 'autosave', 'safety'].map(save) },
    [`POST /api/v1/auctions/${boardAuctionId}/commands`]: { seq: 9999, firstSeq: 9999 },
  })
  await mockRealtime(page, serverTime, { [boardAuctionId]: boardState })
  await page.goto('/')
  await expect(page.locator(byData('bid-card')).first()).toBeVisible()
  await settle(page)
}

const boxOf = async (page: Page, selector: string) =>
  (await page.locator(selector).first().boundingBox())!

for (const width of [960, 1360, 1920]) {
  test(`a message lies over the lots, not over the bids, ${width} px`, async ({ page }) => {
    await open(page, width)
    await page.locator(byData('bid-to-lot')).first().click()
    await expect(page.locator('.a-toast').first()).toBeVisible()
    await settle(page)
    const toast = await boxOf(page, '.a-toast')
    const bids = await boxOf(page, byData('bid-card'))
    expect(toast.x + toast.width).toBeLessThanOrEqual(bids.x)
    // Beside the menu, too.
    expect(toast.x).toBeGreaterThanOrEqual(92)
  })
}

/** Opens one of the tools of the lots, from its button or from "⋯". */
async function openTool(page: Page, name: string) {
  const button = page.locator(byData(name))
  if (!(await button.isVisible())) await page.locator(byData('tools-more')).click()
  await button.click()
  await expect(dialog(page)).toBeVisible()
  await settle(page)
}

test('Import: the focus is on the file, and where the lots go is one line', async ({ page }) => {
  await open(page, 1360)
  await openTool(page, 'tools-import')
  await expect(dialog(page).locator('.a-file-picker__button').first()).toBeFocused()
  const tops = await dialog(page)
    .locator('.import__destination [role="radio"]')
    .evaluateAll((all) => all.map((el) => el.getBoundingClientRect().top))
  expect(tops).toHaveLength(3)
  expect(new Set(tops).size).toBe(1)
})

test('Saves: the focus is on the name, "Load" is an ordinary button', async ({ page }) => {
  await open(page, 1360)
  await openTool(page, 'tools-saves')
  await expect(dialog(page).locator('input').first()).toBeFocused()
  const load = dialog(page).locator(byData('save-load'))
  await expect(load).toHaveCount(3)
  for (const button of await load.all()) {
    await expect(button).toHaveClass(/a-button--secondary/)
    const box = (await button.boundingBox())!
    // It was about 280 px wide, solid red.
    expect(box.width).toBeLessThanOrEqual(180)
    // At the end of its line, the "⋯" after it.
    const item = (await dialog(page).locator(byData('save-item')).first().boundingBox())!
    expect(item.x + item.width - (box.x + box.width)).toBeLessThanOrEqual(64)
  }
})

test('Merge and Split: the focus is on the first field', async ({ page }) => {
  await open(page, 1360)
  await page.locator(byData('lot-actions')).first().click()
  await page.locator(byData('lot-merge')).click()
  await expect(dialog(page).locator('input').first()).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(page.locator('[role="dialog"]')).toHaveCount(0)

  await page.locator(byData('bid-more')).first().click()
  await page.locator(byData('bid-split')).click()
  await expect(dialog(page).locator('.split__row select').first()).toBeFocused()
})

const events: LogEntry[] = Array.from({ length: 24 }, (_, i) => ({
  seq: 40 - i,
  cmdSeq: 40 - i,
  type: 'LotUpdated',
  category: 'lots',
  at: new Date(serverTime).toISOString(),
  actor: { kind: 'streamer', id: 'u-1' },
  changes: [
    { entity: 'lot', id: 'l-1', field: 'name', from: `Game ${39 - i}`, to: `Game ${40 - i}` },
  ],
  undoable: true,
}))

async function openLog(page: Page, width: number, height = 850) {
  await open(page, width, height)
  await page.route('**/api/v1/auctions/*/events*', (route) =>
    route.fulfill({
      json: { items: events, people: { 'u-1': 'Carlic' }, lots: {} },
    }),
  )
  await page.locator(byData('top-more')).click()
  await page.locator(byData('top-log')).click()
  await expect(page.locator(byData('log-list'))).toBeVisible()
  await settle(page)
}

for (const [width, height] of [
  [960, 1000],
  [1360, 850],
  [1366, 650],
  [1920, 1000],
] as const) {
  test(`the log leaves the timer and the bids in use, ${width}x${height}`, async ({ page }) => {
    await openLog(page, width, height)
    const panel = await boxOf(page, '.a-modal__panel')
    const bids = await boxOf(page, byData('bid-card'))
    const timer = await boxOf(page, '.timer')
    expect(panel.x + panel.width).toBeLessThanOrEqual(Math.min(bids.x, timer.x))
    expect(panel.y + panel.height).toBeLessThanOrEqual(height)

    // The filters are one line; at 1360x850 at least seven entries are whole (it was four).
    const person = await boxOf(page, byData('log-person'))
    const kinds = await boxOf(page, byData('log-categories'))
    expect(Math.abs(person.y + person.height / 2 - kinds.y - kinds.height / 2)).toBeLessThan(2)
    const whole = await page.locator('.a-modal__body').evaluate((body) => {
      const area = body.getBoundingClientRect()
      return [...body.querySelectorAll('.log__group')].filter((el) => {
        const box = el.getBoundingClientRect()
        return box.top >= area.top && box.bottom <= area.bottom
      }).length
    })
    expect(whole).toBeGreaterThanOrEqual(height >= 850 ? 7 : 5)

    // Nothing covers the bids: the button takes a click, and the log stays.
    await page.locator(byData('bid-to-lot')).first().click()
    await expect(page.locator(byData('log-list'))).toBeVisible()
  })
}

test('the log: its two buttons come on hover and on keyboard focus', async ({ page }) => {
  await openLog(page, 1360)
  const entry = page.locator(byData('log-group-38'))
  const actions = entry.locator('.log__actions')
  await expect(actions).toHaveCSS('opacity', '0')
  await entry.hover()
  await expect(actions).toHaveCSS('opacity', '1')
  await page.mouse.move(1200, 700)
  await expect(actions).toHaveCSS('opacity', '0')
  await page.locator(byData('log-undo-38')).focus()
  await expect(actions).toHaveCSS('opacity', '1')
  await page.keyboard.press('Escape')
  await expect(page.locator(byData('log-list'))).toHaveCount(0)
  await expect(page.locator(byData('top-more'))).toBeFocused()
})

test('the log: categories are a list where several can be chosen', async ({ page }) => {
  await openLog(page, 1360)
  const asked = page.waitForRequest(/categories=lots(%2C|,)bids/)
  await page.locator(byData('log-categories')).click()
  await page.locator(byData('log-category-lots')).click()
  await page.locator(byData('log-category-bids')).click()
  await asked
  // Escape closes the list, then the log.
  await page.keyboard.press('Escape')
  await expect(page.locator(byData('log-category-lots'))).toHaveCount(0)
  await expect(page.locator(byData('log-list'))).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.locator(byData('log-list'))).toHaveCount(0)
})
