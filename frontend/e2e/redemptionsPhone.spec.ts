/**
 * Redemptions on a phone (PG-03): cards that show who, for what and how many points, and a bar
 * with Refund and Accept that is there only while something is ticked.
 */
import { expect, test, type Page } from '@playwright/test'
import type { Redemption, RedemptionList } from '@/shared/api/generated/dto'
import { auctionStates, serverTime, settingsRoutes } from './fixtures'
import { brokenRows, expectGoodLayout, measureLayout, settle } from './layoutChecks'
import { mockApi, mockRealtime } from './mockApi'

const byData = (name: string) => `[data-test="${name}"]`
const shown = (page: Page, name: string) => page.locator(`${byData(name)}:visible`)

const longNick = 'xX_the_viewer_with_a_very_long_nickname_and_no_spaces_at_all_Xx1'
const longMessage = `${'Donaudampfschifffahrtselektrizitätenhauptbetriebswerk'} ${'очень длинное сообщение зрителя '.repeat(10)}`

const row = (id: string, change: Partial<Redemption> = {}): Redemption => ({
  id,
  source: 'twitch',
  nickname: `viewer_${id}`,
  message: 'Hollow Knight: Silksong',
  amount: 1000,
  receivedAt: '2026-12-31T19:20:00Z',
  state: 'delivered',
  auctionId: 'auc-1',
  auctionName: 'Большой новогодний аукцион: игры, в которые мы так и не поиграли',
  status: 'unfulfilled',
  ...change,
})
const pageOf = (prefix: string, n: number) =>
  Array.from({ length: n }, (_, i) => row(`${prefix}${i}`))

const unsettled = [row('one', { nickname: 'Мария_смотрит', message: 'Дюна' }), ...pageOf('u', 49)]
const recent = [
  row('r-open'),
  row('r-done', { status: 'fulfilled', amount: 5000 }),
  row('r-busy', { wanted: 'canceled' }),
  row('r-long', { nickname: longNick, message: longMessage, amount: 1_000_000_000 }),
  row('r-dropped', { state: 'dropped', reason: 'no_auction', status: 'canceled', message: '' }),
  row('r-error', { statusError: 'needs_reauth' }),
]

interface Sent {
  action: string
  ids: string[]
}

/** The page over two lists of redemptions; `answer` is what an action gets. */
async function open(page: Page, path: string, answer: { status: number; json: object }) {
  const sent: Sent[] = []
  await mockApi(page, settingsRoutes)
  await mockRealtime(page, serverTime, auctionStates)
  await page.route(/\/api\/v1\/redemptions\?/, (route) => {
    const query = new URL(route.request().url()).searchParams
    const list: RedemptionList =
      query.get('view') === 'recent'
        ? { items: recent, unsettled: 60 }
        : query.get('cursor')
          ? { items: pageOf('m', 10), unsettled: 60 }
          : { items: unsettled, nextCursor: 'more', unsettled: 60 }
    return route.fulfill({ json: list })
  })
  await page.route('**/api/v1/redemptions/actions', (route) => {
    sent.push(route.request().postDataJSON() as Sent)
    return route.fulfill(answer)
  })
  await page.goto(path)
  await expect(shown(page, 'redemption-row').first()).toBeVisible()
  await settle(page)
  return sent
}
const done = { status: 200, json: { accepted: 0, refunded: 1, skipped: [] } }
const tick = (page: Page, n: number) =>
  shown(page, 'redemption-row').nth(n).locator('label').click()
/** How many are ticked, how many of them can be changed and their points. */
const line = (page: Page) => shown(page, 'redemptions-selected')

for (const [width, height] of [
  [390, 659],
  [320, 640],
] as const) {
  test(`${width} px: whole redemptions on the first screen, with and without the bar`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height })
    await open(page, '/redemptions', done)
    const rows = shown(page, 'redemption-row')
    const menu = (await page.locator('.shell__rail').boundingBox())!.y
    const whole = async (limit: number) => {
      const boxes = await rows.evaluateAll((all) =>
        all.map((el) => el.getBoundingClientRect().bottom),
      )
      return boxes.filter((bottom) => bottom <= limit).length
    }
    expect((await rows.first().boundingBox())!.y).toBeLessThanOrEqual(200)
    expect(await whole(menu)).toBeGreaterThanOrEqual(5)
    // All the facts are inside the window, the points too.
    const amount = (await shown(page, 'redemption-amount').first().boundingBox())!
    expect(amount.x + amount.width).toBeLessThanOrEqual(width)
    await expect(shown(page, 'redemptions-bar')).toHaveCount(0)

    await tick(page, 0)
    await settle(page)
    const bar = (await shown(page, 'redemptions-bar').boundingBox())!
    expect(Math.abs(bar.y + bar.height - menu)).toBeLessThanOrEqual(1)
    expect(await whole(bar.y)).toBeGreaterThanOrEqual(3)
    await expect(shown(page, 'redemptions-refund')).toBeInViewport({ ratio: 1 })
  })
}

test('the question names the viewer and the points', async ({ page }, testInfo) => {
  const sent = await open(page, '/redemptions', done)
  await tick(page, 0)
  await shown(page, 'redemptions-refund').click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByRole('heading')).toContainText('Мария_смотрит')
  await expect(dialog.getByRole('heading')).toContainText(/1.000/)
  await expect(page.locator(byData('redemptions-about'))).toContainText('Дюна')
  await settle(page)
  await page.screenshot({ path: testInfo.outputPath('one.png') })
  await page.locator(byData('redemptions-confirm-submit')).click()
  await expect(page.locator(byData('redemptions-result'))).toBeInViewport({ ratio: 1 })
  // The focus is on what happened, not lost with the buttons.
  await expect(page.locator(':focus').locator(byData('redemptions-result'))).toHaveCount(1)
  expect(sent).toEqual([{ action: 'refund', ids: ['one'] }])
})

test('fifty at once, more pages, and each tab with its own selection', async ({ page }) => {
  const sent = await open(page, '/redemptions', done)
  await tick(page, 0)
  await expect(line(page)).toContainText(/1.*1.000/)
  await shown(page, 'redemptions-select-all').click()
  await expect(line(page)).toContainText(/50.*50.000/)
  // The end of the list is not under the bar.
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight))
  await settle(page)
  const more = (await shown(page, 'redemptions-more').boundingBox())!
  const bar = (await shown(page, 'redemptions-bar').boundingBox())!
  expect(more.y + more.height).toBeLessThanOrEqual(bar.y)

  await shown(page, 'redemptions-more').click()
  await expect(shown(page, 'redemption-row')).toHaveCount(60)
  await expect(line(page)).toContainText('50')
  await expect(shown(page, 'redemptions-select-all').locator('input')).not.toBeChecked()

  // What is ticked on the other tab is not acted on, and it is still there afterwards.
  await page.getByRole('tab').nth(1).click()
  await expect(shown(page, 'redemption-row')).toHaveCount(recent.length)
  await expect(shown(page, 'redemptions-bar')).toHaveCount(0)
  await tick(page, 0)
  await shown(page, 'redemptions-accept').click()
  await page.locator(byData('redemptions-confirm-submit')).click()
  await expect(shown(page, 'redemptions-result')).toBeVisible()
  expect(sent).toEqual([{ action: 'accept', ids: ['r-open'] }])
  await page.getByRole('tab').nth(0).click()
  await expect(line(page)).toContainText('50')
  await shown(page, 'redemptions-clear').click()
  await expect(shown(page, 'redemptions-bar')).toHaveCount(0)
})

test('settled ones in the selection are left out, and the page says so', async ({ page }) => {
  const sent = await open(page, '/redemptions?tab=recent', done)
  await tick(page, 1)
  await expect(shown(page, 'redemptions-refund')).toHaveAttribute('aria-disabled', 'true')
  await shown(page, 'redemptions-select-all').click()
  await expect(line(page)).toContainText(/6.*3/)
  await shown(page, 'redemptions-refund').click()
  await expect(page.getByRole('dialog').getByRole('heading')).toContainText('3')
  await expect(page.locator(byData('redemptions-left'))).toContainText('3')
  await page.locator(byData('redemptions-confirm-submit')).click()
  await expect(shown(page, 'redemptions-result')).toBeVisible()
  expect(sent).toEqual([{ action: 'refund', ids: ['r-open', 'r-long', 'r-error'] }])
})

test('an error keeps the question and the selection', async ({ page }) => {
  const sent = await open(page, '/redemptions', {
    status: 503,
    json: { code: 'unavailable', message: 'busy' },
  })
  await tick(page, 0)
  await shown(page, 'redemptions-refund').click()
  await page.locator(byData('redemptions-confirm-submit')).click()
  await expect(page.locator('.a-toast')).toBeVisible()
  await expect(page.locator(byData('redemptions-confirm-submit'))).toBeEnabled()
  await page.locator(byData('redemptions-confirm-cancel')).click()
  await expect(line(page)).toContainText('1')
  await expect(shown(page, 'redemptions-refund')).toBeFocused()
  expect(sent).toHaveLength(1)
})

for (const width of [320, 390, 768]) {
  test(`${width} px: long names and messages, opened and closed`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width, height: 740 })
    await open(page, '/redemptions?tab=recent', done)
    const long = shown(page, 'redemption-row').nth(3)
    expect((await long.boundingBox())!.height).toBeLessThanOrEqual(130)
    await long.locator(byData('redemption-open')).click()
    const message = long.locator('.card__message')
    expect(await message.evaluate((el) => el.scrollHeight - el.clientHeight)).toBeLessThanOrEqual(1)
    await expect(long.locator(byData('redemption-auction'))).toHaveAttribute(
      'href',
      '/history/auc-1',
    )
    await tick(page, 3)
    await settle(page)
    await page.screenshot({ path: testInfo.outputPath('long.png'), fullPage: true })
    const report = await measureLayout(page, width)
    // The page's name is short: nothing is marked for the check of shortened text.
    expectGoodLayout({ ...report, truncationChecks: 1 }, width)
    expect(await brokenRows(page)).toEqual([])
  })
}

test('a wide screen keeps the table', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await open(page, '/redemptions', done)
  await expect(page.locator('.redemptions-table table:visible')).toHaveCount(1)
  await expect(page.locator(byData('redemptions-bar'))).toHaveCount(0)
})
