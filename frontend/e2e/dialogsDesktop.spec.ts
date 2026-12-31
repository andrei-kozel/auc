/**
 * What opens over the board on a wide screen (DT-09, DT-13, DT-15, DT-23): messages and the log lie
 * over the lots, never over the timer and the bids; Import and Saves have a desktop's shape.
 */
import { expect, test, type Page } from '@playwright/test'
import { boardAuctionId, boardRoutes, boardState, serverTime } from './fixtures'
import { settle } from './layoutChecks'
import { mockApi, mockRealtime } from './mockApi'

test.use({ isMobile: false, hasTouch: false, deviceScaleFactor: 1 })

const byData = (name: string) => `[data-test="${name}"]`
const dialog = (page: Page) => page.locator('[role="dialog"]').last()

async function open(page: Page, width: number, height = 850) {
  await page.setViewportSize({ width, height })
  await mockApi(page, {
    ...boardRoutes,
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
