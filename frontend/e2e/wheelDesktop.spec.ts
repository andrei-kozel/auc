/**
 * The wheel page in a wide window (DT-02, DT-17): one screen, the wheel takes all the room its
 * card has, and nothing moves from "ready" through a game to its result.
 */
import { expect, test, type Page } from '@playwright/test'
import { bid, lot, meta, state as buildState } from '@/features/auction/__fixtures__/builders'
import { defaultSettings } from '@/features/settings/store'
import type { WheelSettings } from '@/shared/api/contract'
import { signedInRoutes } from './fixtures'
import { expectGoodLayout, measureLayout, settle } from './layoutChecks'
import { wheelServer } from './wheelServer'

const byData = (name: string) => `[data-test="${name}"]`
const names = [
  'Hollow Knight: Silksong',
  'S.T.A.L.K.E.R. 2: Heart of Chornobyl',
  'Ведьмак 3: Дикая Охота',
  'Hades II',
]
const lots = Array.from({ length: 20 }, (_, i) =>
  lot(`l${i + 1}`, i + 1, `${names[i % 4]}${i < 4 ? '' : ` ${i}`}`, [bid(`b${i}`, 2000 - i * 50)]),
)

async function open(page: Page, wheel: Partial<WheelSettings> = {}, hits: string[] = [], few = 0) {
  const settings = defaultSettings()
  const state = buildState({
    seq: 10,
    auction: meta({ id: 'auc-1' }),
    lots: few ? lots.slice(0, few) : lots,
  })
  const server = wheelServer({
    state,
    hits,
    roundMs: 1200,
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
  await server.attach(page)
  await page.goto('/wheel?source=auction')
  await expect(page.locator(byData('wheel-slots')).locator('li').first()).toBeVisible()
  await settle(page)
}

const boxOf = async (page: Page, selector: string) => (await page.locator(selector).boundingBox())!

/** Texts in the corners of the card that lie on the wheel. */
const onTheWheel = (page: Page) =>
  page.evaluate(() => {
    const wheel = document.querySelector('.wheel__stage')!.getBoundingClientRect()
    const r = wheel.width / 2
    const [cx, cy] = [wheel.left + r, wheel.top + r]
    const found: string[] = []
    for (const corner of document.querySelectorAll(
      '.wheel__about, .wheel__actions, .wheel__notes, .wheel__seal',
    )) {
      const walker = document.createTreeWalker(corner, NodeFilter.SHOW_TEXT)
      while (walker.nextNode()) {
        const text = walker.currentNode
        if (!text.textContent?.trim()) continue
        const range = document.createRange()
        range.selectNodeContents(text)
        for (const b of range.getClientRects()) {
          const dx = Math.max(b.left - cx, 0, cx - b.right)
          const dy = Math.max(b.top - cy, 0, cy - b.bottom)
          if (Math.hypot(dx, dy) < r) found.push(text.textContent.trim())
        }
      }
    }
    return found
  })

// Before: 579 px at 1360x850, 459 at 1536x730, 729 at 1920x1000, and the page was always longer.
for (const [width, height, least] of [
  [1360, 850, 680],
  [1366, 650, 480],
  [1536, 730, 560],
  [1920, 1000, 830],
  [1024, 768, 420],
  [960, 1000, 460],
  [2560, 1300, 1000],
] as const) {
  test(`one screen, the wheel fills its card, ${width}x${height}`, async ({ page }) => {
    await page.setViewportSize({ width, height })
    await open(page)
    const wheel = await boxOf(page, '.wheel__stage')
    expect(wheel.width).toBeGreaterThanOrEqual(least)
    expect(Math.abs(wheel.width - wheel.height)).toBeLessThanOrEqual(1)
    const page_ = await page.evaluate(() => [
      document.documentElement.scrollWidth,
      document.documentElement.scrollHeight,
    ])
    expect(page_).toEqual([width, height])
    // The list is as high as the wheel's card.
    const card = await boxOf(page, '.wheel__stage-card')
    const list = await boxOf(page, '.wheel__side .slots')
    expect([list.y, list.height]).toEqual([card.y, card.height])
    // The format is chosen in the spin settings only.
    await expect(page.locator(byData('game-format'))).toHaveCount(0)
    await expect(page.locator(byData('wheel-settings-open'))).toContainText('·')
    expectGoodLayout(await measureLayout(page, width), width)
  })
}

for (const [width, height] of [
  [1360, 850],
  [1366, 650],
  [1024, 768],
] as const) {
  test(`a game: nothing moves, all of it is in sight, ${width}x${height}`, async ({ page }) => {
    await page.setViewportSize({ width, height })
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await open(page, { format: 'dropout', autoNext: false }, ['l1', 'l2', 'l3'], 4)
    const boxes = async () => {
      const list = []
      for (const name of ['wheel-source', 'wheel-settings-open'])
        list.push(await boxOf(page, byData(name)))
      return [...list, await boxOf(page, '[data-wheel-main]'), await boxOf(page, '.wheel__stage')]
    }
    const inSight = async (...all: string[]) => {
      for (const name of all)
        await expect(page.locator(byData(name)), name).toBeInViewport({ ratio: 1 })
    }
    const spin = page.locator(`${byData('wheel-spin')}:not([aria-disabled="true"])`)
    const before = await boxes()
    for (let round = 1; round <= 2; round++) {
      await spin.click()
      await expect(page.locator(byData('wheel-countdown'))).toBeVisible()
      await inSight('game-round', 'game-auto', 'game-give-up', 'wheel-under')
      expect(await boxes()).toEqual(before)
      await expect(page.locator('.slots__row--out')).toHaveCount(round)
      await inSight('game-round', 'game-auto', 'game-give-up', 'game-result')
      expect(await boxes()).toEqual(before)
      expect(await onTheWheel(page)).toEqual([])
    }
    // The format stays while the game runs.
    await page.locator(byData('wheel-settings-open')).click()
    await expect(page.locator(byData('wheel-format-locked'))).toBeVisible()
    await expect(page.locator(`${byData('game-format')} [role="radio"]`).first()).toBeDisabled()
    await page.keyboard.press('Escape')

    await spin.click()
    await expect(page.locator(byData('wheel-winner-name'))).toHaveText('Hades II')
    expect(await boxes()).toEqual(before)
    await page.keyboard.press('Escape')
    await expect(page.locator(byData('wheel-winner-name'))).toHaveCount(0)
    await inSight('game-show-all', 'wheel-show-result', 'game-result')
    expect(await boxes()).toEqual(before)
    expect(await onTheWheel(page)).toEqual([])
  })
}

test('the minus takes the place of the colour, on hover and with the keyboard', async ({
  browser,
}) => {
  // The other tests are a phone's: this one has a mouse.
  const context = await browser.newContext({
    viewport: { width: 1360, height: 850 },
    hasTouch: false,
    isMobile: false,
    reducedMotion: 'reduce',
  })
  const page = await context.newPage()
  await open(page)
  const row = page.locator('.slots__row').nth(2)
  const minus = row.locator(byData('wheel-take-off'))
  const name = row.locator('.slots__name')
  const before = await name.boundingBox()
  // The whole name: "Ведьмак 3: Дикая Охота" was cut at 1360 px.
  expect(await name.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0)
  await expect(minus).toHaveCSS('opacity', '0')
  await row.hover()
  await expect(minus).toHaveCSS('opacity', '1')
  expect(await name.boundingBox()).toEqual(before)
  await page.mouse.move(900, 400)
  await expect(minus).toHaveCSS('opacity', '0')
  await page.locator(byData('wheel-take-off')).nth(1).focus()
  await page.keyboard.press('Tab')
  await expect(minus).toBeFocused()
  await expect(minus).toHaveCSS('opacity', '1')
  await context.close()
})
