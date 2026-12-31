/**
 * The other pages on a desktop (DT-04, 05, 11, 12, 16, 19, 20): one left edge, one line for one
 * thing, and what matters above the fold.
 */
import { expect, test, type Page } from '@playwright/test'
import {
  boardAuctionId,
  handle,
  historyRoutes,
  moderatorRoutes,
  publicAuctionId,
  publicRoutes,
  serverTime,
  settingsRoutes,
  signedInRoutes,
  viewerId,
} from './fixtures'
import { settle } from './layoutChecks'
import { mockApi, mockRealtime, type ApiRoutes } from './mockApi'

test.use({ isMobile: false, hasTouch: false, deviceScaleFactor: 1 })

const byData = (name: string) => `[data-test="${name}"]`

interface Screen {
  path: string
  routes: ApiRoutes
  ready: string
}

async function open(page: Page, { path, routes, ready }: Screen, width = 1360, height = 850) {
  await page.setViewportSize({ width, height })
  await mockApi(page, routes)
  await mockRealtime(page, serverTime)
  await page.goto(path)
  await expect(page.locator(ready).first()).toBeVisible()
  await settle(page)
}

const box = async (page: Page, selector: string) =>
  (await page.locator(selector).first().boundingBox())!

const history: Screen = {
  path: '/history',
  routes: { ...historyRoutes, 'GET /api/v1/auctions': { items: [] } },
  ready: 'h1',
}
const dashboard: Screen = {
  path: '/dashboard',
  routes: signedInRoutes,
  ready: byData('winner-row'),
}
const viewer: Screen = {
  path: `/dashboard/viewers/${viewerId}`,
  routes: signedInRoutes,
  ready: byData('viewer-bid'),
}

test.describe('one left edge for every page (DT-12)', () => {
  const pages: Record<string, Screen> = {
    history,
    'one auction': {
      path: `/history/${boardAuctionId}`,
      routes: historyRoutes,
      ready: byData('result-lot'),
    },
    redemptions: {
      path: '/redemptions',
      routes: { ...settingsRoutes, 'GET /api/v1/redemptions': { items: [], unsettled: 0 } },
      ready: byData('redemptions-empty'),
    },
    dashboard,
    'one viewer': viewer,
    settings: { path: '/settings', routes: settingsRoutes, ready: byData('settings-initial') },
    account: { path: '/account', routes: signedInRoutes, ready: byData('home-handle') },
    moderating: {
      path: '/mod',
      routes: { ...signedInRoutes, 'GET /api/v1/moderating': { items: [] } },
      ready: byData('mod-list-empty'),
    },
  }
  for (const [name, screen] of Object.entries(pages)) {
    test(`${name}: starts beside the menu`, async ({ page }) => {
      for (const width of [1360, 1920]) {
        await open(page, screen, width, 1000)
        const rail = await box(page, '.shell__rail')
        const content = await box(page, '.shell__main > :last-child')
        expect(Math.round(content.x - rail.x - rail.width), `${width} px`).toBe(20)
        expect(content.width).toBeLessThanOrEqual(1280)
      }
    })
  }

  test("a moderator's dashboard is as wide as the streamer's", async ({ page }) => {
    await open(page, dashboard)
    const own = await box(page, byData('dashboard-kpis'))
    await open(page, {
      path: `/mod/${handle}/dashboard`,
      routes: moderatorRoutes,
      ready: byData('winner-row'),
    })
    // This one has no channel, so no menu: the page may be a little wider.
    expect((await box(page, byData('dashboard-kpis'))).width).toBeGreaterThanOrEqual(own.width)
  })

  test('the logo of a public page stands over its content', async ({ page }) => {
    const pages: [string, string][] = [
      [`/@${handle}`, byData('public-auction')],
      [`/@${handle}/auctions/${publicAuctionId}`, byData('detail-lot')],
    ]
    for (const [path, ready] of pages)
      for (const width of [1360, 1920, 2560]) {
        await open(page, { path, routes: publicRoutes, ready }, width, 1000)
        const logo = await box(page, '.public__brand')
        const content = await page.locator('.public__main').evaluate((el) => {
          return el.getBoundingClientRect().left + parseFloat(getComputedStyle(el).paddingLeft)
        })
        expect(Math.abs(logo.x - content), `${width} px`).toBeLessThan(1)
      }
  })
})
