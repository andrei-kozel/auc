/**
 * The board on a desktop (DT-01, 03, 06, 07, 08, 18), for the streamer and for a moderator: one
 * screen with the timer and the bids always in view, one header line, one line per lot in half a
 * window.
 */
import { expect, test, type Page } from '@playwright/test'
import type { AuctionState, BidCheck } from '@/shared/api/contract'
import { bid, lot } from '@/features/auction/__fixtures__/builders'
import { rejectedCheck, reviewCheck } from '@/features/auction/__fixtures__/checks'
import {
  boardAuctionId,
  boardRoutes,
  boardState,
  handle,
  moderatedState,
  moderatorRoutes,
  serverTime,
} from './fixtures'
import { measureLayout, settle } from './layoutChecks'
import { mockApi, mockRealtime } from './mockApi'

test.use({ isMobile: false, hasTouch: false, deviceScaleFactor: 1 })

const byData = (name: string) => `[data-test="${name}"]`
const roles = ['streamer', 'moderator'] as const
type Role = (typeof roles)[number]

const manyLots = (count: number) =>
  Array.from({ length: count }, (_, i) =>
    lot(`lot-${i}`, i + 1, `Game number ${i + 1}`, [bid(`b-${i}`, 5000 - i)]),
  )

async function open(
  page: Page,
  role: Role,
  size: readonly [number, number],
  change: Partial<AuctionState> = {},
) {
  await page.unrouteAll({ behavior: 'ignoreErrors' })
  await page.setViewportSize({ width: size[0], height: size[1] })
  await mockApi(page, role === 'moderator' ? moderatorRoutes : boardRoutes)
  await mockRealtime(page, serverTime, {
    [boardAuctionId]: { ...(role === 'moderator' ? moderatedState : boardState), ...change },
  })
  await page.goto(role === 'moderator' ? `/mod/${handle}` : '/')
  await expect(page.locator(byData('wide-board'))).toBeVisible()
  await expect(page.locator(byData('bid-card')).first()).toBeVisible()
  await settle(page)
}

/** The box that scrolls the lots: the table's, or the list's in half a window. */
const lotScroll = '.lot-table, [data-test="lots-scroll"]'
const lotRows = `${byData('lot-row')}, .lot-card`

const pageScrolls = (page: Page) =>
  page.evaluate(() => document.documentElement.scrollHeight - window.innerHeight)

for (const role of roles)
  test(`${role}: one screen, and the timer and the bids never leave it`, async ({ page }) => {
    test.setTimeout(90_000)
    // First lot, whole lots: measured in a real browser on 2027-01-01.
    for (const [width, height, first, whole] of [
      [1360, 850, 232, 12],
      [1366, 650, 232, 8],
      [1536, 730, 232, 9],
      [1920, 1000, 232, 15],
      [1360, 600, 232, 6],
      [1024, 768, 210, 11],
      [960, 1000, 210, 16],
    ] as const) {
      const size = `${width}x${height}`
      await open(page, role, [width, height], { lots: manyLots(60) })
      expect.soft(await pageScrolls(page), `the page scrolls at ${size}`).toBeLessThanOrEqual(0)
      const seen = await page.locator(lotRows).evaluateAll((rows, scroll) => {
        const end = document.querySelector(scroll)!.getBoundingClientRect().bottom
        const boxes = rows.map((row) => row.getBoundingClientRect())
        return { top: boxes[0]!.top, whole: boxes.filter((b) => b.bottom <= end + 0.5).length }
      }, lotScroll)
      expect.soft(seen.top, `first lot at ${size}`).toBeLessThanOrEqual(first)
      expect.soft(seen.whole, `whole lots at ${size}`).toBeGreaterThanOrEqual(whole)

      await page.locator(lotScroll).evaluate((el) => el.scrollBy(0, 1500))
      await expect.soft(page.locator(byData('timer-toggle'))).toBeInViewport({ ratio: 1 })
      await expect.soft(page.locator(byData('bid-card')).first()).toBeInViewport({ ratio: 0.3 })
      if (width >= 1100)
        await expect.soft(page.locator('.lot-table thead th').first()).toBeInViewport({ ratio: 1 })
      expect.soft((await measureLayout(page, width)).scrollWidth).toBeLessThanOrEqual(width)
    }
  })

for (const role of roles)
  test(`${role}: the header is one line, whatever the names are`, async ({ page }) => {
    for (const width of [900, 960, 1024, 1100, 1280, 1360, 1920]) {
      await open(page, role, [width, 850])
      const bar = page.locator(byData('top-bar'))
      const parts = await bar.evaluate((el) =>
        [...el.children]
          .filter((part) => !part.classList.contains('a-visually-hidden'))
          .map((part) => {
            const { top, bottom, left, right } = part.getBoundingClientRect()
            return { top, bottom, left, right, text: part.textContent?.trim().slice(0, 30) }
          }),
      )
      const box = (await bar.boundingBox())!
      expect.soft(box.height, `header at ${width}`).toBeLessThanOrEqual(44)
      parts.forEach((part, i) => {
        expect.soft(part.right, `"${part.text}" at ${width}`).toBeLessThanOrEqual(width)
        const next = parts[i + 1]
        // The title and the way back reach into the gap with their focus rings.
        if (next) expect.soft(part.right, `"${part.text}" at ${width}`).toBeLessThan(next.left + 9)
      })
      expect.soft((await measureLayout(page, width)).clipped).toEqual([])
      // A moderator always sees whose auction it is.
      if (role === 'moderator')
        await expect.soft(page.locator(byData('mod-streamer'))).toBeInViewport({ ratio: 0.9 })
    }
  })

test('what the header has no room for is behind its "⋯"', async ({ page }) => {
  await open(page, 'streamer', [960, 850])
  await page.locator(byData('top-more')).click()
  const menu = page.locator('.a-popover__panel')
  await expect(menu).toContainText(boardState.auction.name)
  for (const name of ['top-log', 'top-new-auction', 'auction-type', 'top-end-auction'])
    await expect(menu.locator(byData(name))).toBeVisible()
  await menu.locator(byData('auction-type')).click()
  await expect(page.locator(`${byData('auction-type-form')} select`)).toBeFocused()
})

test('in a low window the page scrolls, and the timer and the bids stay', async ({ page }) => {
  // A 1360x850 window at a zoom of 150 %.
  await open(page, 'streamer', [907, 567], { lots: manyLots(60) })
  expect(await pageScrolls(page)).toBeGreaterThan(1000)
  await page.evaluate(() => window.scrollBy(0, 1500))
  await expect(page.locator(byData('timer-toggle'))).toBeInViewport({ ratio: 1 })
  await expect(page.locator(byData('bid-card')).first()).toBeInViewport({ ratio: 0.3 })
})

test('tabbing backwards stops a row below the names of the columns', async ({ page }) => {
  await open(page, 'streamer', [1360, 850], { lots: manyLots(60) })
  const row = page.locator(byData('lot-row')).nth(20)
  const table = page.locator('.lot-table')
  await table.evaluate((el) => el.scrollTo(0, 1600))
  await row.locator(byData('lot-actions')).focus()
  const box = (await row.boundingBox())!
  const head = (await page.locator('.lot-table thead th').first().boundingBox())!
  expect(box.y).toBeGreaterThanOrEqual(head.y + head.height - 8)
})

test('300 lots are drawn a screen at a time, up to the last one', async ({ page }) => {
  await open(page, 'streamer', [1360, 850], { lots: manyLots(300) })
  expect(await page.locator(byData('lot-row')).count()).toBeLessThan(60)
  await page.locator('.lot-table').evaluate((el) => el.scrollTo(0, el.scrollHeight))
  await expect(page.getByText('Game number 300', { exact: true })).toBeInViewport({ ratio: 1 })
  expect(await pageScrolls(page)).toBeLessThanOrEqual(0)
})

test('with AI checks the first bid is in view with its buttons', async ({ page }) => {
  const paid = (id: string, check: BidCheck) =>
    bid(id, 5000, { nickname: 'viewer42', message: 'сталкер 2 давай', source: 'twitch', check })
  const pending = [
    paid('c-1', reviewCheck()),
    paid('c-2', rejectedCheck()),
    paid('c-3', reviewCheck()),
  ]
  await open(page, 'streamer', [1366, 650], { pending })
  const cards = page.locator(byData('bid-card'))
  await expect.soft(cards.first().locator(byData('bid-more'))).toBeInViewport({ ratio: 1 })
  await page.setViewportSize({ width: 1360, height: 850 })
  for (const card of await cards.all())
    expect.soft((await card.boundingBox())!.height).toBeLessThanOrEqual(245)
  const first = cards.first()
  await expect(first).toBeInViewport({ ratio: 1 })
  for (const part of ['check-score', 'check-short', 'check-link', 'bid-more'])
    await expect.soft(first.locator(byData(part)).first()).toBeInViewport({ ratio: 1 })
  await first.locator(byData('check-toggle')).click()
  await expect(first.locator(byData('check-reasons'))).toBeVisible()
  await expect(cards.nth(1).locator(byData('check-reasons'))).toBeHidden()
})

test('the contributors leave room for the name and for the bar of the chance', async ({ page }) => {
  const own = bid('b-own', 900, { nickname: 'the_streamer', participantId: 'p-own', staff: true })
  const viewer = bid('b-v', 100, { nickname: 'NightOwl_42', participantId: 'p-v' })
  // One type for all: no Type column.
  const { type } = boardState.auction
  await open(page, 'streamer', [1360, 850], {
    lots: [
      lot('lot-1', 1, 'S.T.A.L.K.E.R. 2: Heart of Chornobyl', [own], { type }),
      lot('lot-2', 2, 'Hades II', [viewer], { type }),
    ],
  })
  const rows = page.locator(byData('lot-row'))
  await expect(rows.first().locator('.lot-row__contributors')).toHaveText('')
  await expect(rows.nth(1).locator(byData('contributors'))).toContainText('NightOwl_42')
  expect((await rows.first().locator('.lot-row__contributors').boundingBox())!.width).toBeLessThan(
    130,
  )
  await expect(rows.first().locator('.lot-row__bar')).toBeVisible()
  const cut = await rows
    .first()
    .locator(byData('lot-name'))
    .evaluate((el) => el.scrollWidth - el.clientWidth)
  expect(cut).toBeLessThanOrEqual(0)
})

test('the lots to place a bid in stand beside it: the bid and the timer stay', async ({ page }) => {
  for (const [width, height] of [
    [1360, 850],
    [1366, 650],
    [960, 1000],
  ] as const) {
    await open(page, 'streamer', [width, height], {
      lots: manyLots(20),
      pending: [bid('q-1', 90, { nickname: 'viewer42', message: 'minecraft pls' })],
    })
    for (const name of ['bid-place', 'bid-new-lot']) {
      await page.locator(byData(name)).first().click()
      const panel = (await page.locator('.a-popover__panel').boundingBox())!
      const card = (await page.locator(byData('bid-card')).first().boundingBox())!
      const time = (await page.locator(byData('timer-minus')).boundingBox())!
      const size = `${name} at ${width}x${height}`
      expect.soft(panel.x + panel.width, size).toBeLessThanOrEqual(Math.min(card.x, time.x))
      expect.soft(panel.x, size).toBeGreaterThanOrEqual(0)
      expect.soft(panel.y + panel.height, size).toBeLessThanOrEqual(height)
      await page.keyboard.press('Escape')
      await expect(page.locator(byData(name)).first()).toBeFocused()
    }
  }
})

test('solid red is for Start and the first bid; the wheel once the time is up', async ({
  page,
}) => {
  const solid = () =>
    page
      .locator('main .a-button--primary, main .a-badge--solid')
      .evaluateAll((all) =>
        all.map((el) => el.closest('[data-test]')?.getAttribute('data-test')).sort(),
      )
  const pending = ['q-1', 'q-2', 'q-3'].map((id) => bid(id, 90, { message: 'minecraft pls' }))
  await open(page, 'streamer', [1360, 850], { pending })
  expect(await solid()).toEqual(['bid-new-lot', 'timer-toggle'])
  const timer = { ...boardState.timer, state: 'stopped' as const, remainingMs: 0, runMs: 60_000 }
  await open(page, 'streamer', [1360, 850], { pending, timer })
  expect(await solid()).toEqual(['bid-new-lot', 'timer-toggle', 'top-spin-wheel'])
})
