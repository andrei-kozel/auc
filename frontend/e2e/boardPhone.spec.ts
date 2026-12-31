/**
 * The board on a phone (PG-01, PG-02, PG-05, PG-08, PG-10): the first bid and the first lot stand
 * high on the first screen, for the streamer and for a moderator, in both languages; a form's
 * button is in sight in a window as low as one with the keyboard open.
 */
import { expect, test, type Page } from '@playwright/test'
import type { AuctionState } from '@/shared/api/contract'
import { presetPermissions } from '@/features/moderators/presets'
import {
  boardAuctionId,
  boardRoutes,
  boardState,
  handle,
  moderatedState,
  moderatorRoutes,
  serverTime,
} from './fixtures'
import { expectGoodLayout, measureLayout, settle } from './layoutChecks'
import { mockApi, mockRealtime } from './mockApi'

const byData = (name: string) => `[data-test="${name}"]`

async function open(
  page: Page,
  { moderator = false, state }: { moderator?: boolean; state?: AuctionState } = {},
) {
  await mockApi(page, moderator ? moderatorRoutes : boardRoutes)
  await mockRealtime(page, serverTime, {
    [boardAuctionId]: state ?? (moderator ? moderatedState : boardState),
  })
  await page.goto(moderator ? `/mod/${handle}` : '/')
  await expect(page.locator(byData('phone-board'))).toBeVisible()
}

/** Where the first of these cards starts, and how many are whole above the bottom menu. */
async function firstScreen(page: Page, cards: string) {
  await settle(page)
  const rail = page.locator('.shell__rail')
  const menu = (await rail.count()) ? await rail.boundingBox() : null
  const view = page.viewportSize()!
  const bottom = menu && menu.width > menu.height ? menu.y : view.height
  const boxes = await page
    .locator(cards)
    .evaluateAll((all) => all.map((el) => el.getBoundingClientRect().toJSON() as DOMRect))
  expect(boxes.length, cards).toBeGreaterThan(0)
  return {
    top: boxes[0]!.top,
    firstEnds: boxes[0]!.bottom,
    whole: boxes.filter((b) => b.bottom <= bottom).length,
    bottom,
  }
}

for (const moderator of [false, true])
  test(`${moderator ? 'moderator' : 'streamer'}: bids and lots start high`, async ({ page }) => {
    for (const [width, height, top] of [
      [390, 659, 250],
      [320, 640, 265],
      [844, 390, 190],
    ] as const) {
      await page.unrouteAll({ behavior: 'ignoreErrors' })
      await page.setViewportSize({ width, height })
      await open(page, { moderator })
      const bids = await firstScreen(page, byData('bid-card'))
      expect.soft(bids.top, `first bid at ${width}`).toBeLessThanOrEqual(top)
      if (width < 500)
        expect.soft(bids.firstEnds, `first bid whole at ${width}`).toBeLessThanOrEqual(bids.bottom)
      await page.getByRole('tab').nth(1).click()
      const lots = await firstScreen(page, '.lot-card')
      expect.soft(lots.top, `first lot at ${width}`).toBeLessThanOrEqual(top)
      expectGoodLayout(await measureLayout(page, width), width)
    }
  })

test('a moderator without the timer right has the time in the header, and it stays', async ({
  page,
}) => {
  await page.setViewportSize({ width: 360, height: 640 })
  const state: AuctionState = {
    ...moderatedState,
    viewer: { ...moderatedState.viewer!, permissions: presetPermissions.helper },
  }
  await open(page, { moderator: true, state })
  await expect(page.locator(byData('phone-timer-toggle'))).toHaveCount(0)
  const time = page.locator(byData('phone-timer-digits'))
  await expect(time).toBeVisible()
  expect((await firstScreen(page, byData('bid-card'))).top).toBeLessThanOrEqual(200)
  await page.evaluate(() => window.scrollTo(0, 400))
  await expect(time).toBeInViewport()
  const tabs = (await page.getByRole('tablist').boundingBox())!
  const digits = (await time.boundingBox())!
  expect(digits.y + digits.height).toBeLessThanOrEqual(tabs.y)
})

for (const [name, steps, submit] of [
  ['bid', ['queue-add-toggle'], 'queue-add-submit'],
  ['lot', ['tab', 'phone-add-lot'], 'add-lot-submit'],
] as const)
  test(`the form of a ${name} fits a window with the keyboard open`, async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 360 })
    await open(page)
    for (const step of steps)
      await (step === 'tab' ? page.getByRole('tab').nth(1) : page.locator(byData(step))).click()
    await settle(page)
    await expect(page.locator(byData(submit))).toBeInViewport({ ratio: 1 })
    await expect(page.locator('.a-modal input').first()).toBeFocused()
    await expect(page.locator('.a-modal input').first()).toBeInViewport({ ratio: 1 })
    // Safari zooms into a field with smaller text (PG-05).
    const sizes = await page
      .locator('.a-modal input')
      .evaluateAll((all) => all.map((el) => parseFloat(getComputedStyle(el).fontSize)))
    expect(Math.min(...sizes)).toBeGreaterThanOrEqual(16)
    expectGoodLayout(await measureLayout(page, 360), 360)
  })

// An iPhone keeps the page's size and lays the keyboard over it: only visualViewport tells.
test('a form stands above a keyboard that lies over the page', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 659 })
  await page.addInitScript(() => {
    const view = Object.assign(new EventTarget(), { height: 659, offsetTop: 0, scale: 1 })
    Object.defineProperty(window, 'visualViewport', { value: view })
    addEventListener('test:keyboard', () => {
      view.height = 340
      view.dispatchEvent(new Event('resize'))
    })
  })
  await open(page)
  await page.locator(byData('queue-add-toggle')).click()
  await settle(page)
  await page.evaluate(() => dispatchEvent(new Event('test:keyboard')))
  await settle(page)
  for (const part of ['.a-modal__panel', '.a-modal input:focus', byData('queue-add-submit')]) {
    const box = (await page.locator(part).boundingBox())!
    expect.soft(box.y, part).toBeGreaterThanOrEqual(0)
    expect.soft(box.y + box.height, part).toBeLessThanOrEqual(340)
  }
})

test('an ended auction shows the winner first, then the lots', async ({ page }) => {
  const winner = boardState.lots[0]!
  const state: AuctionState = {
    ...boardState,
    pending: [],
    auction: {
      ...boardState.auction,
      status: 'ended',
      winner: {
        lotId: winner.id,
        lotName: winner.name,
        total: winner.total,
        effective: winner.effective,
        method: 'topBid',
      },
    },
  }
  for (const width of [320, 390, 844, 1360]) {
    await page.unrouteAll({ behavior: 'ignoreErrors' })
    await page.setViewportSize({ width, height: 740 })
    await mockApi(page, boardRoutes)
    await mockRealtime(page, serverTime, { [boardAuctionId]: state })
    await page.goto('/')
    await expect(page.locator(byData('ended-winner'))).toHaveText(winner.name)
    await expect(page.locator(byData('ended-new-auction'))).toBeInViewport({ ratio: 1 })
    await expect(page.locator(`${byData('phone-timer')}, ${byData('timer-panel')}`)).toHaveCount(0)
    await settle(page)
    expectGoodLayout(await measureLayout(page, width), width)
  }
})
