/**
 * Wheel games and the ticket page in a browser at 360 px (M7-01, M7-02, M7-03): whole games
 * against a stand-in server (`wheelServer`), and tickets this browser really checks.
 */
import { expect, test, type Page } from '@playwright/test'
import { bid, lot, meta, state as buildState } from '@/features/auction/__fixtures__/builders'
import { drawnTicket } from '@/features/tickets/__fixtures__/tickets'
import { defaultSettings } from '@/features/settings/store'
import type { WheelSettings } from '@/shared/api/contract'
import type { WheelTicket } from '@/shared/api/generated/dto'
import { signedInRoutes } from './fixtures'
import { expectGoodLayout, expectWholeRows, measureLayout, settle } from './layoutChecks'
import { mockApi } from './mockApi'
import { wheelServer } from './wheelServer'

const byData = (name: string) => `[data-test="${name}"]`
const long = 'The Lord of the Rings: The Return of the King — Extended Edition (2003)'

const lots = [
  lot('l1', 1, long, [bid('b1', 100)]),
  lot('l2', 2, 'Hades II', [bid('b2', 200)]),
  lot('l3', 3, 'Frieren', [bid('b3', 700)]),
  lot('l4', 4, 'Donaudampfschifffahrtselektrizitätenhauptbetriebswerkbau', [bid('b4', 400)]),
]

function server(wheel: Partial<WheelSettings>, hits: string[], roundMs?: number) {
  const settings = defaultSettings()
  const state = buildState({ seq: 10, auction: meta({ id: 'auc-1' }), lots })
  return wheelServer({
    state,
    hits,
    roundMs,
    routes: {
      ...signedInRoutes,
      'GET /api/v1/settings': { ...settings, wheel: { ...settings.wheel, ...wheel } },
      'GET /api/v1/auctions/current': {
        auction: { id: 'auc-1', name: 'Friday', type: 'games', status: 'live' },
      },
      'GET /api/v1/auctions/auc-1': state,
      'GET /api/v1/wheel': { version: 0, items: [], spin: null, game: null },
    },
  })
}

async function openWheel(page: Page) {
  await page.goto('/wheel?source=auction')
  await expect(page.locator(byData('wheel-slots')).locator('li').first()).toBeVisible()
}

async function goodLayout(page: Page) {
  await settle(page)
  expectGoodLayout(await measureLayout(page, 360), 360)
}

const winner = (page: Page) => page.locator(byData('wheel-winner-name'))
const out = (page: Page) => page.locator('.slots__row--out')

test('a Dropout plays by itself to the end', async ({ page }) => {
  const game = server({ format: 'dropout', autoNext: true }, ['l3', 'l1', 'l4'])
  await game.attach(page)
  await openWheel(page)
  await goodLayout(page)
  await page.locator(byData('wheel-spin')).click()
  await expect(out(page)).toHaveCount(1)
  await expect(page.locator(byData('game-result'))).toContainText('Frieren')
  await expect(winner(page)).toHaveCount(0)
  await goodLayout(page)
  // Nobody presses anything: the rounds follow each other.
  await expect(winner(page)).toHaveText('Hades II', { timeout: 15_000 })
  expect(game.commands).toEqual(['wheel.start', 'wheel.spin', 'wheel.spin', 'wheel.spin'])
  await goodLayout(page)
})

test('a Battle Royale is played by hand to the end and confirmed', async ({ page }) => {
  const game = server({ format: 'battle', autoNext: false }, ['l1', 'l4', 'l1'])
  await game.attach(page)
  await openWheel(page)
  const button = page.locator(byData('wheel-spin'))
  await button.click()
  await expect(page.locator(byData('game-result'))).toContainText('200')
  await expect(page.locator(byData('wheel-points-won'))).toHaveCount(1)
  await goodLayout(page)
  await expectWholeRows(page)
  await button.click()
  await expect(out(page)).toHaveCount(2)
  await button.click()
  await expect(winner(page)).toHaveText(long)
  await page.locator(byData('wheel-confirm')).click()
  await page.locator(byData('wheel-confirm-submit')).click()
  await expect.poll(() => game.commands[game.commands.length - 1]).toBe('wheel.confirm')
})

test('a refresh in the middle of a round tells nothing early and goes on', async ({ page }) => {
  const game = server({ format: 'dropout', autoNext: true }, ['l3', 'l1', 'l4'], 3000)
  await game.attach(page)
  await openWheel(page)
  await page.locator(byData('wheel-spin')).click()
  await expect(page.locator(byData('wheel-countdown'))).toBeVisible()
  await page.reload()
  await expect(page.locator(byData('wheel-countdown'))).toBeVisible()
  await expect(page.locator(byData('game-round'))).toContainText('4')
  await expect(out(page)).toHaveCount(0)
  await expect(out(page)).toHaveCount(1)
  // This tab started the game, so it plays the next round after the refresh too.
  await expect.poll(() => game.commands.length, { timeout: 10_000 }).toBe(3)
})

test('a second tab follows the same game and may press together', async ({ page, context }) => {
  const game = server({ format: 'dropoutClassic', autoNext: false }, ['l3', 'l1', 'l4'], 1500)
  await game.attach(page)
  await openWheel(page)
  const second = await context.newPage()
  await game.attach(second)
  await openWheel(second)
  await page.locator(byData('wheel-spin')).click()
  for (const tab of [page, second]) await expect(out(tab)).toHaveCount(1)

  // Pressed at once: a click of Playwright's would wait for a button that is gone while the other
  // tab's round turns, and press it for the round after.
  for (const tab of [page, second]) await expect(tab.locator(byData('wheel-spin'))).toBeEnabled()
  const press = (selector: string) => document.querySelector<HTMLElement>(selector)?.click()
  await Promise.all([page, second].map((tab) => tab.evaluate(press, byData('wheel-spin'))))
  for (const tab of [page, second]) {
    await expect(out(tab)).toHaveCount(2)
    await expect(tab.locator('.a-toast')).toHaveCount(0)
  }
  expect(game.commands.filter((type) => type === 'wheel.spin')).toHaveLength(2)
  await second.locator(byData('wheel-spin')).click()
  for (const tab of [page, second]) await expect(winner(tab)).toHaveText('Hades II')
})

test('a lot is taken off the wheel and put back', async ({ page }) => {
  const game = server({}, [])
  await game.attach(page)
  await openWheel(page)
  const rows = page.locator(byData('wheel-slots')).locator('li')
  await page.locator('[data-wheel-lot="l2"]').click()
  await expect(rows).toHaveCount(3)
  const back = page.locator(byData('wheel-put-back'))
  await expect(back).toBeFocused()
  await goodLayout(page)
  await back.press('Enter')
  await expect(rows).toHaveCount(4)
  await expect(page.locator('[data-wheel-lot="l2"]')).toBeFocused()
})

async function openTicket(page: Page, ticket: WheelTicket) {
  const api = await mockApi(page, { 'GET /api/public/tickets/t-2': ticket })
  await page.goto('/tickets/t-2')
  await expect(page.locator(byData('ticket-verdict'))).toBeVisible()
  return api
}

const lotNames = { l1: long, l4: 'Donaudampfschifffahrtselektrizitätenhauptbetriebswerkbau' }
async function longTicket(): Promise<WheelTicket> {
  const ticket = await drawnTicket('battle')
  for (const slot of ticket.draw!.slots)
    slot.name = lotNames[slot.key as keyof typeof lotNames] ?? slot.name
  return ticket
}

test('ticket: this browser finds the same result', async ({ page }) => {
  const api = await openTicket(page, await longTicket())
  await expect(page.locator('.verdict--good')).toBeVisible()
  await expect(page.locator('meta[name="robots"]')).toHaveAttribute('content', 'noindex')
  await goodLayout(page)
  expect(api.unmocked).toEqual([])
})

test('ticket: a changed result is found', async ({ page }) => {
  const ticket = await longTicket()
  ticket.draw!.winner = ticket.draw!.slots.find((s) => s.key !== ticket.draw!.winner)!.key
  await openTicket(page, ticket)
  await expect(page.locator('.verdict--bad')).toBeVisible()
  await goodLayout(page)
})

for (const width of [360, 1280]) {
  test(`the wheel keeps its place when the last round stops (${width} px)`, async ({
    page,
  }, testInfo) => {
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await page.setViewportSize({ width, height: 900 })
    const game = server({ format: 'dropout', autoNext: false }, ['l3', 'l1', 'l4'])
    await game.attach(page)
    await openWheel(page)
    const button = page.locator(byData('wheel-spin'))
    const top = () =>
      page.locator('.wheel__stage').evaluate((el) => el.getBoundingClientRect().top + scrollY)
    for (let round = 1; round < 3; round++) {
      await button.click()
      await expect(out(page)).toHaveCount(round)
      await expect(button).not.toHaveAttribute('aria-disabled', 'true')
    }
    await button.click()
    await expect(page.locator(byData('wheel-countdown'))).toBeVisible()
    await expect(page.locator(byData('game-result')).filter({ hasText: /\S/ })).toHaveCount(0)
    const before = await top()
    await page.screenshot({ path: testInfo.outputPath('turning.png') })
    await expect(out(page)).toHaveCount(3)
    // One more press in the moment before the result changes nothing. First of all: a picture can
    // take longer than that moment, and the press would land on the dialog.
    // (A phone has no button then, the hub is there in both.)
    await page.locator(byData('wheel-hub')).click({ force: true })
    expect(Math.abs((await top()) - before)).toBeLessThanOrEqual(1)
    await page.screenshot({ path: testInfo.outputPath('stopped.png') })
    await expect(winner(page)).toHaveText('Hades II')
    await expect(winner(page)).toBeFocused()
    expect(Math.abs((await top()) - before)).toBeLessThanOrEqual(1)
    expect(game.commands.filter((type) => type === 'wheel.start')).toHaveLength(1)
  })
}
