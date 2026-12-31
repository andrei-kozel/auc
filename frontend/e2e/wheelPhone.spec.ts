/**
 * The wheel page on a phone (WH-01, WH-02): the whole wheel is in the window and keeps its place
 * from "ready" to the result, and so does the button, in both languages.
 */
import { expect, test, type Page } from '@playwright/test'
import {
  bid,
  lot,
  meta,
  state as buildState,
  timer,
} from '@/features/auction/__fixtures__/builders'
import type { AuctionState } from '@/shared/api/contract'
import { defaultSettings } from '@/features/settings/store'
import { signedInRoutes } from './fixtures'
import { brokenRows, expectGoodLayout, measureLayout, settle } from './layoutChecks'
import { wheelServer } from './wheelServer'

const byData = (name: string) => `[data-test="${name}"]`

const lots = [
  lot('l1', 1, 'The Lord of the Rings: The Return of the King (2003)', [bid('b1', 100)]),
  lot('l2', 2, 'Hades II', [bid('b2', 200)]),
  lot('l3', 3, 'Frieren', [bid('b3', 700)]),
  lot('l4', 4, 'Donaudampfschifffahrtselektrizitätenhauptbetriebswerkbau', [bid('b4', 400)]),
]

function server(patch: Partial<AuctionState> = {}, hits: string[] = []) {
  const state = buildState({ seq: 10, auction: meta({ id: 'auc-1' }), lots, ...patch })
  return wheelServer({
    state,
    hits,
    roundMs: 1500,
    routes: {
      ...signedInRoutes,
      'GET /api/v1/settings': defaultSettings(),
      'GET /api/v1/auctions/current': {
        auction: { id: 'auc-1', name: 'Большой новогодний аукцион', type: 'games', status: 'live' },
      },
      'GET /api/v1/auctions/auc-1': state,
      'GET /api/v1/wheel': { version: 0, items: [], spin: null, game: null },
    },
  })
}

async function open(page: Page, patch?: Partial<AuctionState>, hits?: string[]) {
  await page.unrouteAll({ behavior: 'ignoreErrors' })
  await server(patch, hits).attach(page)
  await page.goto('/wheel?source=auction')
  await expect(page.locator(byData('wheel-slots')).locator('li').first()).toBeVisible()
}

interface Box {
  x: number
  y: number
  width: number
  height: number
}
async function box(page: Page, selector: string): Promise<Box> {
  const found = await page.locator(selector).boundingBox()
  expect(found, selector).not.toBeNull()
  return found!
}
const wheelBox = (page: Page) => box(page, '.wheel__stage')

const queued = bid('q1', 50, { fromQueue: true, nickname: 'kira' })
const blocked: [string, string, Partial<AuctionState>][] = [
  ['bids wait', 'wheel-go-queue', { pending: [queued, { ...queued, id: 'q2' }] }],
  [
    'the timer runs',
    'wheel-pause-timer',
    {
      timer: timer({
        state: 'running',
        endsAtMs: Date.now() + 3_600_000,
        runningSinceMs: Date.now(),
      }),
    },
  ],
]

for (const [width, height] of [
  [320, 640],
  [360, 640],
  [393, 659],
  [430, 850],
] as const) {
  test(`the whole wheel keeps its place in every state, ${width}x${height}`, async ({ page }) => {
    await page.setViewportSize({ width, height })
    await page.emulateMedia({ reducedMotion: 'no-preference' })

    /** The wheel between the top and the bar, the main button above the menu. */
    async function fits(state: string, main: string) {
      const wheel = await wheelBox(page)
      const bar = await box(page, byData('wheel-bar'))
      const button = await box(page, main)
      const menu = await box(page, '.shell__rail')
      expect(wheel.y, state).toBeGreaterThanOrEqual(0)
      expect(wheel.y + wheel.height, state).toBeLessThanOrEqual(bar.y)
      expect(button.y + button.height, state).toBeLessThanOrEqual(menu.y)
      expect(await brokenRows(page), state).toEqual([])
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width)
      return wheel
    }

    await open(page, {}, ['l3'])
    const ready = await fits('ready', byData('wheel-spin'))
    // As large as the window allows: its width, or its height on the shortest phones.
    expect(ready.width).toBeGreaterThanOrEqual(width - 32)
    // Spin has the row to itself.
    expect((await box(page, byData('wheel-spin'))).width).toBeGreaterThanOrEqual(width - 32)

    await page.locator(byData('wheel-spin')).click()
    await expect(page.locator(byData('wheel-countdown'))).toBeVisible()
    expect(await fits('turning', byData('wheel-turning'))).toEqual(ready)

    await expect(page.locator(byData('wheel-winner-name'))).toHaveText('Frieren')
    await expect(page.locator(byData('wheel-winner-name'))).toBeFocused()
    const result = await box(page, byData('wheel-bar'))
    expect(await wheelBox(page)).toEqual(ready)
    // The bar covers no more than the lowest edge.
    expect(result.y).toBeGreaterThan(ready.y + ready.height * 0.8)
    await expect(page.locator(byData('wheel-confirm'))).toBeInViewport({ ratio: 1 })
    expect(await brokenRows(page)).toEqual([])

    // Playwright scrolls the page to press a button that still moves: the result has come up first.
    await page
      .locator(byData('wheel-bar'))
      .evaluate((bar) =>
        Promise.all(bar.getAnimations({ subtree: true }).map((a) => a.finished.catch(() => {}))),
      )
    await page.locator(byData('wheel-winner-close')).click()
    await expect(page.locator(byData('wheel-spin'))).toBeVisible()
    expect(await fits('result hidden', byData('wheel-spin'))).toEqual(ready)

    for (const [name, way, patch] of blocked) {
      await open(page, patch)
      expect(await fits(name, byData(way)), name).toEqual(ready)
      await page.emulateMedia({ reducedMotion: 'reduce' })
      await settle(page)
      expectGoodLayout(await measureLayout(page, width), width)
      await page.emulateMedia({ reducedMotion: 'no-preference' })
    }
  })
}

for (const [width, height] of [
  [568, 320],
  [740, 360],
  [852, 393],
] as const) {
  test(`a phone on its side: the wheel left, the controls right, ${width}x${height}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height })
    await open(page, {}, ['l3'])
    const ready = await wheelBox(page)
    const button = await box(page, byData('wheel-spin'))
    expect(ready.y).toBeGreaterThanOrEqual(0)
    expect(ready.y + ready.height).toBeLessThanOrEqual(height)
    expect(ready.height).toBeGreaterThan(height * 0.68)
    expect(button.x).toBeGreaterThan(ready.x + ready.width)
    await expect(page.locator(byData('wheel-spin'))).toBeInViewport({ ratio: 1 })
    expect(await brokenRows(page)).toEqual([])

    await page.locator(byData('wheel-spin')).click()
    await expect(page.locator(byData('wheel-winner-name'))).toHaveText('Frieren')
    expect(await wheelBox(page)).toEqual(ready)
    await expect(page.locator(byData('wheel-confirm'))).toBeInViewport({ ratio: 1 })

    // The lists scroll; the wheel stays.
    await page.evaluate(() => window.scrollTo(0, 200))
    expect(Math.abs((await wheelBox(page)).y - ready.y)).toBeLessThan(1)
  })
}

test('the hub is a circle, and not by aspect-ratio (WH-03) @english', async ({ page }) => {
  // CI has no Safari, which stretches an absolutely placed box with aspect-ratio and a flex child.
  await open(page)
  const hub = page.locator(byData('wheel-hub'))
  const { width, height } = await box(page, byData('wheel-hub'))
  expect(Math.abs(width - height)).toBeLessThan(0.5)
  expect(await hub.evaluate((el) => getComputedStyle(el).aspectRatio)).toBe('auto')
})
