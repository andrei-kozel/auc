/**
 * The other pages on a desktop (DT-04, 05, 11, 12, 16, 19, 20): one left edge, one line for one
 * thing, and what matters above the fold.
 */
import { expect, test, type Page } from '@playwright/test'
import {
  dashboardSummary,
  viewerBid,
  viewerProfile,
} from '@/features/dashboard/__fixtures__/dashboard'
import type { AuctionSummary, Redemption } from '@/shared/api/contract'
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
import { publicAuction } from '@/features/public/__fixtures__/public'
import { measureLayout, settle } from './layoutChecks'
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

const ended = (id: string, change: Partial<AuctionSummary> = {}): AuctionSummary => ({
  id,
  name: 'Friday night games',
  type: 'games',
  typeLabel: '',
  status: 'ended',
  createdAt: '2026-12-30T19:00:00Z',
  endedAt: '2026-12-30T21:00:00Z',
  winner: { lotId: 'l1', lotName: 'Hollow Knight', total: 9000, effective: 9000, method: 'topBid' },
  lotCount: 13,
  bidCount: 14,
  total: 40_241,
  ...change,
})
const longName = 'Большой новогодний аукцион: игры, в которые мы так и не поиграли, часть вторая'
const history: Screen = {
  path: '/history',
  routes: {
    ...historyRoutes,
    'GET /api/v1/auctions': {
      items: [
        ended('a1', { name: longName, type: 'custom:c-2', typeLabel: longName, hidden: true }),
        ended('a2', {
          winner: { lotId: 'l1', lotName: longName, total: 2e9, effective: 2e9, method: 'wheel' },
          total: 2_016_133_335,
        }),
        ended('a3', { winner: undefined }),
        ...Array.from({ length: 17 }, (_, i) => ended(`b${i}`)),
      ],
    },
  },
  ready: byData('history-item'),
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

test.describe('history: one line per auction (DT-05)', () => {
  /** Rows that are whole inside the window. */
  const whole = (page: Page) =>
    page
      .locator(byData('history-item'))
      .evaluateAll(
        (rows) => rows.filter((row) => row.getBoundingClientRect().bottom <= innerHeight).length,
      )

  test('thirteen auctions on a screen, under each other in columns', async ({ page }, testInfo) => {
    await open(page, history)
    await page.screenshot({ path: testInfo.outputPath('history.png') })
    expect(await whole(page)).toBeGreaterThanOrEqual(13)
    for (const part of ['.row__type', '.row__date', '.row__won', '.row__menu']) {
      const lefts = await page
        .locator(part)
        .evaluateAll((all) => all.map((el) => Math.round(el.getBoundingClientRect().left)))
      expect(new Set(lefts).size, part).toBe(1)
    }
  })

  for (const width of [900, 960, 1024, 1199, 1200, 1366, 1920]) {
    test(`${width} px: rows of one height, nothing sticks out`, async ({ page }) => {
      await open(page, history, width, 768)
      const rows = await page.locator(byData('history-item')).evaluateAll((all) =>
        all.map((row) => {
          const right = row.getBoundingClientRect().right
          const out = [...row.querySelectorAll('p, h2, button')].filter(
            (el) => el.getBoundingClientRect().right > right,
          )
          return { height: row.getBoundingClientRect().height, out: out.length }
        }),
      )
      for (const row of rows) {
        expect(row.height).toBeLessThanOrEqual(57)
        expect(row.out).toBe(0)
      }
      const report = await measureLayout(page, width)
      expect(report.scrollWidth).toBeLessThanOrEqual(width)
      expect(report.clipped).toEqual([])
    })
  }

  test('the menu has the whole name, and hides an auction', async ({ page }) => {
    await open(page, history)
    const sent: unknown[] = []
    await page.route('**/api/v1/auctions/a2/visibility', (route) => {
      sent.push(route.request().postDataJSON())
      return route.fulfill({ status: 204 })
    })
    const row = page.locator(byData('history-item')).nth(1)
    await expect(row.locator(byData('history-hidden'))).toHaveCount(0)
    await page.locator(byData('history-more-actions')).nth(1).click()
    await expect(page.locator('.a-menu__head')).toContainText(longName)
    await page.locator(byData('history-menu-hide')).click()
    await expect(row.locator(byData('history-hidden'))).toBeVisible()
    expect(sent).toEqual([{ hidden: true }])
  })
})

test.describe('redemptions: one line each, seven columns that fit (DT-04)', () => {
  const longMessage = `${'Donaudampfschifffahrtselektrizitätenhauptbetriebswerk'} please, please`
  const redemption = (id: string, change: Partial<Redemption> = {}): Redemption => ({
    id,
    source: 'twitch',
    nickname: `viewer_${id}`,
    message: 'Hollow Knight: Silksong',
    amount: 1000,
    receivedAt: '2026-12-31T19:20:00Z',
    state: 'delivered',
    auctionId: 'auc-1',
    auctionName: 'Friday night games',
    status: 'unfulfilled',
    ...change,
  })
  const recent = [
    redemption('long', {
      nickname: 'very_long_twitch_nickname',
      message: longMessage,
      auctionName: longName,
      amount: 1_000_000_000,
    }),
    redemption('done', { status: 'fulfilled' }),
    redemption('dropped', {
      state: 'dropped',
      reason: 'cap',
      status: 'canceled',
      message: '',
      auctionId: undefined,
      auctionName: undefined,
    }),
    redemption('error', { statusError: 'still_counted' }),
    ...Array.from({ length: 36 }, (_, i) => redemption(`r${i}`)),
  ]
  const redemptions: Screen = {
    path: '/redemptions?tab=recent',
    routes: { ...settingsRoutes, 'GET /api/v1/redemptions': { items: recent, unsettled: 3 } },
    ready: `${byData('redemption-row')}:visible`,
  }
  const rows = (page: Page) => page.locator(`${byData('redemption-row')}:visible`)
  const cut = (page: Page) => rows(page).first().locator('.redemptions-table__cut')

  for (const width of [900, 960, 1024, 1366, 1920]) {
    test(`${width} px: the table fits, and a row is one line`, async ({ page }, testInfo) => {
      await open(page, redemptions, width, 850)
      await page.screenshot({ path: testInfo.outputPath(`redemptions-${width}.png`) })
      const room = await page
        .locator('.a-table-scroll:visible')
        .evaluate((el) => el.scrollWidth - el.clientWidth)
      expect(room, 'the table scrolls sideways').toBeLessThanOrEqual(0)
      const heights = await rows(page).evaluateAll((all) =>
        all.map((row) => Math.round(row.getBoundingClientRect().height)),
      )
      // The usual ones, the one with the longest texts too; a problem may take more lines.
      expect(Math.max(heights[0]!, heights[1]!, ...heights.slice(4))).toBeLessThanOrEqual(37)
      const link = rows(page).first().getByRole('link')
      expect((await link.boundingBox())!.height).toBeGreaterThanOrEqual(24)
      expect((await measureLayout(page, width)).clipped).toEqual([])
    })
  }

  test('what is cut has a title, and is whole in the row the keyboard is on', async ({ page }) => {
    await open(page, redemptions)
    await expect(cut(page)).toHaveCount(3)
    for (const [i, text] of ['very_long_twitch_nickname', longMessage, longName].entries())
      await expect(cut(page).nth(i)).toHaveAttribute('title', text)
    await page.locator(`${byData('redemptions-select-all')}:visible input`).focus()
    await page.keyboard.press('Tab')
    const hidden = await cut(page).evaluateAll((all) =>
      all.map((el) => el.scrollWidth - el.clientWidth),
    )
    expect(Math.max(...hidden)).toBeLessThanOrEqual(0)
  })

  test('the buttons come with the first tick, move nothing and stay in view', async ({ page }) => {
    await open(page, redemptions)
    const refund = page.locator(`${byData('redemptions-refund')}:visible`)
    await expect(refund).toHaveCount(0)
    const before = (await rows(page).first().boundingBox())!.y
    await rows(page).first().locator('label').click()
    await expect(refund).toBeEnabled()
    expect((await rows(page).first().boundingBox())!.y).toBe(before)
    await rows(page).last().locator('label').click()
    await expect(refund).toBeInViewport({ ratio: 1 })
    await refund.click()
    await expect(page.getByRole('dialog').getByRole('heading')).toContainText('2')
  })
})

test.describe('dashboard: the numbers first, no empty cards (DT-11)', () => {
  const lines = (page: Page, selector: string) =>
    page
      .locator(selector)
      .evaluateAll(
        (all) => new Set(all.map((el) => Math.round(el.getBoundingClientRect().top))).size,
      )

  const summary = dashboardSummary({
    totals: { points: 2_016_252_598, channelPoints: 500, donations: 0, manual: 2e9, money: [] },
  })
  const noMoney: Screen = {
    ...dashboard,
    routes: { ...signedInRoutes, 'GET /api/v1/dashboard/summary': summary },
  }
  const heights = (page: Page) =>
    page.locator('.kpi').evaluateAll((all) => all.map((el) => el.getBoundingClientRect().height))

  test('low cards of one height, and both filters on one line', async ({ page }, testInfo) => {
    for (const [width, rows] of [
      [900, 2],
      [1024, 2],
      [1366, 1],
      [1920, 1],
    ] as const) {
      await open(page, noMoney, width, 850)
      await page.screenshot({ path: testInfo.outputPath(`dashboard-${width}.png`) })
      expect(Math.max(...(await heights(page))), `${width} px`).toBeLessThanOrEqual(86)
      expect(await lines(page, '.kpi')).toBe(rows)
      const report = await measureLayout(page, width)
      expect(report.scrollWidth).toBeLessThanOrEqual(width)
      expect(report.clipped).toEqual([])
      if (rows > 1) continue
      expect(await lines(page, '.filters__top .a-chip')).toBe(1)
      expect((await box(page, byData('kpi-auctions'))).y).toBeLessThanOrEqual(215)
    }
  })

  test('money donations stand beside the split of the points', async ({ page }, testInfo) => {
    for (const width of [900, 1366]) {
      await open(page, dashboard, width, 850)
      await page.screenshot({ path: testInfo.outputPath(`money-${width}.png`) })
      expect(await lines(page, '.kpi')).toBe(2)
      // Three currencies with the longest amounts take a second line in a narrow window.
      expect(Math.max(...(await heights(page)))).toBeLessThanOrEqual(width > 1000 ? 86 : 104)
    }
  })

  test('the chart is as high as what is beside it, a winner is one line', async ({ page }) => {
    await open(page, dashboard)
    const chart = await box(page, byData('dashboard-chart'))
    const activity = await box(page, '.activity')
    expect(Math.abs(chart.height - activity.height)).toBeLessThanOrEqual(1)
    expect((await page.locator(byData('winner-row')).nth(1).boundingBox())!.height).toBeLessThan(50)
  })
})

test('one viewer: a bid is one line, with a message under it at most (DT-16)', async ({
  page,
}, testInfo) => {
  const items = [
    ...Array.from({ length: 12 }, () => viewerBid({ message: 'Disco Elysium' })),
    viewerBid(),
    viewerBid({
      auctionName: longName,
      lotName: longName,
      amount: 1_000_000_000,
      source: 'manual',
    }),
  ]
  const profile = viewerProfile({ participantId: viewerId, items })
  const path = `GET /api/v1/dashboard/viewers/${viewerId}`
  const screen = { ...viewer, routes: { ...signedInRoutes, [path]: profile } }
  for (const width of [900, 1024, 1360, 1920]) {
    await open(page, screen, width, 850)
    await page.screenshot({ path: testInfo.outputPath(`viewer-${width}.png`), fullPage: true })
    const heights = await page
      .locator(byData('viewer-bid'))
      .evaluateAll((all) => all.map((el) => el.getBoundingClientRect().height))
    expect(Math.max(...heights.slice(0, 12)), `${width} px`).toBeLessThanOrEqual(40)
    expect(heights[12]).toBeLessThanOrEqual(62)
    const report = await measureLayout(page, width)
    expect(report.scrollWidth).toBeLessThanOrEqual(width)
    expect(report.clipped).toEqual([])
  }
})

test.describe('public page: auctions first (DT-19)', () => {
  const base = `/api/public/s/${handle}/auctions`
  const quiet = publicAuction({ id: 'p-2', winner: undefined, participantCount: 0 })
  const publicPage: Screen = {
    path: `/@${handle}`,
    routes: { ...publicRoutes, [`GET ${base}`]: { items: [publicAuction({ id: 'p-1' }), quiet] } },
    ready: byData('public-auction'),
  }
  const input = (page: Page, name: string) => page.locator(`input${byData(name)}`)

  test('types, dates and nickname on one line, no trophy without a winner', async ({
    page,
  }, testInfo) => {
    for (const width of [900, 1024, 1366, 1920]) {
      await open(page, publicPage, width, 850)
      await page.screenshot({ path: testInfo.outputPath(`public-${width}.png`) })
      const first = await box(page, byData('public-auction'))
      expect(first.y, `${width} px`).toBeLessThanOrEqual(width < 1100 ? 385 : 320)
      const report = await measureLayout(page, width)
      expect(report.scrollWidth).toBeLessThanOrEqual(width)
      expect(report.clipped).toEqual([])
      await expect(input(page, 'filter-from')).toBeHidden()
      const cards = page.locator(byData('public-auction'))
      await expect(cards.nth(0).locator('.card__trophy')).toBeVisible()
      await expect(cards.nth(1).locator('.card__trophy')).toBeHidden()
      await expect(cards.nth(1)).not.toContainText(/\b0 /, { useInnerText: true })
    }
  })

  test('dates open from their button, and a label says them when closed', async ({
    page,
  }, testInfo) => {
    await open(page, publicPage)
    const button = page.locator(byData('filter-search'))
    await button.focus()
    await page.keyboard.press('Enter')
    await expect(button).toHaveAttribute('aria-expanded', 'true')
    await page.keyboard.press('Tab')
    await expect(input(page, 'filter-from')).toBeFocused()
    await input(page, 'filter-from').fill('2026-11-05')
    await expect(page.locator(byData('active-dates'))).toBeHidden()
    await page.screenshot({ path: testInfo.outputPath('dates.png') })
    await button.click()
    await expect(input(page, 'filter-from')).toBeHidden()
    await expect(page.locator(byData('active-dates'))).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('closed.png') })

    // Dates that are refused stay in view with the reason.
    await button.click()
    await input(page, 'filter-to').fill('2026-11-01')
    await button.click()
    await expect(page.locator(`${byData('filter-fields')} .a-field__error`)).toBeVisible()
    await page.locator(byData('filter-clear')).click()
    await expect(input(page, 'filter-from')).toBeHidden()
    await expect(button).toBeFocused()
  })

  test('the nickname keeps the focus, and its rule moves nothing', async ({ page }, testInfo) => {
    await open(page, publicPage)
    const before = await box(page, byData('public-auction'))
    const nickname = input(page, 'filter-nickname')
    await expect(page.locator('.auctions__nick .a-field__hint')).toBeHidden()
    await nickname.fill('Kira M')
    await expect(page.locator('.auctions__nick .a-field__hint')).toBeVisible()
    expect((await box(page, byData('public-auction'))).y).toBe(before.y)
    await page.screenshot({ path: testInfo.outputPath('nickname.png') })
    const asked = page.waitForRequest((request) => request.url().endsWith('?nickname=Kira%20M'))
    await nickname.press('Enter')
    await asked
    await expect(nickname).toBeFocused()
    await expect(page.locator(byData('active-nickname'))).toBeHidden()
    await expect(page.locator(byData('filter-clear'))).toBeVisible()
  })
})

test.describe('settings: a switch stands near its words (DT-20)', () => {
  const settings: Screen = {
    path: '/settings',
    routes: settingsRoutes,
    ready: byData('settings-initial'),
  }

  test('rows are at most 720 px wide, in every section', async ({ page }, testInfo) => {
    for (const width of [960, 1024, 1360, 1920, 2560]) {
      await open(page, settings, width, 850)
      await page.screenshot({ path: testInfo.outputPath(`settings-${width}.png`) })
      const rows = await page
        .locator('.settings__content section .setting-row')
        .evaluateAll((all) => all.map((el) => el.getBoundingClientRect().width))
      expect(rows.length).toBeGreaterThan(10)
      expect(Math.max(...rows), `${width} px`).toBeLessThanOrEqual(720)
      const report = await measureLayout(page, width)
      expect(report.scrollWidth).toBeLessThanOrEqual(width)
      expect(report.clipped).toEqual([])
    }
  })

  test('a linked section stays in place while the ones above it load', async ({ page }) => {
    const ready = byData('settings-initial')
    await open(page, { ...settings, path: '/settings#moderators', ready })
    await expect
      .poll(async () => Math.round((await box(page, '#moderators')).y))
      .toBeLessThanOrEqual(40)
    // The user's own scrolling is not undone when something grows.
    await page.mouse.move(700, 400)
    await page.mouse.wheel(0, -600)
    await expect.poll(async () => (await box(page, '#moderators')).y).toBeGreaterThan(300)
    await page.locator('#twitch').evaluate((el) => (el.style.paddingBottom = '50px'))
    await settle(page)
    expect((await box(page, '#moderators')).y).toBeGreaterThan(300)
  })

  test('what holds for the three rules is said once above them', async ({ page }) => {
    await open(page, settings)
    const hint = page.locator(byData('settings-extend-hint'))
    const text = (await hint.locator('p').last().innerText()).trim()
    await expect(page.getByText(text)).toHaveCount(1)
    const first = await box(page, byData('settings-extendOnNewLot'))
    expect((await hint.boundingBox())!.y).toBeLessThan(first.y)
    await expect(page.getByRole('group', { description: text })).toHaveCount(1)
  })
})
