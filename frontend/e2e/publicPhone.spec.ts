/**
 * The public page on a phone (PG-04, PG-13): the auctions start near the top, dates and nickname
 * open from "Search", what is searched for can be seen and removed, and the link to the live page
 * is red only while an auction runs.
 */
import { expect, test, type Page } from '@playwright/test'
import { publicAuction, publicLive } from '@/features/public/__fixtures__/public'
import { handle, publicRoutes } from './fixtures'
import { expectWholeRows, settle } from './layoutChecks'
import { mockApi, type ApiRoutes } from './mockApi'

const byData = (name: string) => `[data-test="${name}"]`
const base = `/api/public/s/${handle}`

async function open(page: Page, routes: ApiRoutes = {}) {
  await mockApi(page, { ...publicRoutes, ...routes })
  await page.goto(`/@${handle}`)
  await expect(page.locator(byData('public-auction')).first()).toBeVisible()
  await settle(page)
}

for (const [width, height, whole] of [
  [390, 659, 2],
  [320, 640, 1],
] as const) {
  test(`${width} px: auctions on the first screen`, async ({ page }) => {
    await page.setViewportSize({ width, height })
    const plain = Array.from({ length: 6 }, (_, i) => publicAuction({ id: `p-${i}` }))
    await open(page, { [`GET ${base}/auctions`]: { items: plain } })
    const boxes = await page
      .locator(byData('public-auction'))
      .evaluateAll((all) => all.map((el) => el.getBoundingClientRect().toJSON() as DOMRect))
    // The longest name there may be takes three lines at 320 px.
    expect(boxes[0]!.y).toBeLessThanOrEqual(width === 320 ? 300 : 290)
    expect(boxes.filter((box) => box.bottom <= height).length).toBeGreaterThanOrEqual(whole)
    await expect(page.locator(byData('filter-fields'))).toBeHidden()
  })
}

test('search with the keyboard: open, find, see and remove what is searched for', async ({
  page,
}, testInfo) => {
  await open(page)
  const asked: string[] = []
  page.on('request', (request) => {
    const url = new URL(request.url())
    if (url.pathname === `${base}/auctions`) asked.push(url.search)
  })
  const button = page.locator(byData('filter-search'))
  const fields = page.locator(byData('filter-fields'))
  await expect(button).toHaveAttribute('aria-expanded', 'false')
  await button.focus()
  await page.keyboard.press('Enter')
  await expect(button).toHaveAttribute('aria-expanded', 'true')
  await expect(fields).toBeVisible()
  await expectWholeRows(page)
  await page.screenshot({ path: testInfo.outputPath('search.png') })
  // The fields are the next stop, and Escape leads back.
  await button.focus()
  await page.keyboard.press('Tab')
  await expect(page.locator(`input${byData('filter-from')}`)).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(fields).toBeHidden()
  await expect(button).toBeFocused()

  await button.press('Enter')
  await page.locator(`input${byData('filter-from')}`).fill('2026-11-01')
  await page.locator(`input${byData('filter-nickname')}`).fill('Kira M')
  await page.locator(`input${byData('filter-nickname')}`).press('Enter')
  await expect(fields).toBeHidden()
  await expect(button).toBeFocused()
  await expect(page.locator(byData('active-nickname'))).toHaveText('Kira M')
  await expect(page.locator(byData('active-nickname'))).toBeInViewport({ ratio: 1 })
  await expect(page.locator(byData('active-dates'))).toBeInViewport({ ratio: 1 })
  expect(asked.at(-1)).toBe('?from=2026-11-01&nickname=Kira%20M')
  await page.screenshot({ path: testInfo.outputPath('found.png') })

  await page.locator(byData('active-dates')).getByRole('button').click()
  await expect(page.locator(byData('active-dates'))).toHaveCount(0)
  await expect(button).toBeFocused()
  await expect.poll(() => asked.at(-1)).toBe('?nickname=Kira%20M')
  await page.locator(byData('filter-clear')).click()
  await expect(page.locator(byData('filter-active'))).toHaveCount(0)
  await expect.poll(() => asked.at(-1)).toBe('')
})

test('a wrong range keeps the fields open and says why', async ({ page }) => {
  await open(page)
  await page.locator(byData('filter-search')).click()
  await page.locator(`input${byData('filter-from')}`).fill('2026-11-05')
  await page.locator(`input${byData('filter-to')}`).fill('2026-11-01')
  await page.locator(byData('filter-find')).click()
  await expect(page.locator(byData('filter-fields')).locator('.a-field__error')).toBeVisible()
  await expect(page.locator(byData('active-dates'))).toHaveCount(0)
})

for (const width of [320, 390, 1280]) {
  test(`${width} px: the live link turns red without moving anything`, async ({ page }) => {
    await page.setViewportSize({ width, height: 700 })
    let answer = () => {}
    const waiting = new Promise<void>((resolve) => (answer = resolve))
    await mockApi(page, publicRoutes)
    await page.route(`**${base}/live`, async (route) => {
      await waiting
      await route.fulfill({ json: publicLive() })
    })
    await page.goto(`/@${handle}`)
    const link = page.locator(byData('public-live-link'))
    await expect(page.locator(byData('public-auction')).first()).toBeVisible()
    await settle(page)
    await expect(page.locator(byData('public-live-off'))).toBeVisible()
    await expect(page.locator(byData('public-live-on'))).toBeHidden()
    const places = () =>
      page
        .locator(`${byData('public-live-link')}, ${byData('public-name')}, [role="tab"]`)
        .evaluateAll((all) => all.map((el) => JSON.stringify(el.getBoundingClientRect())))
    const before = await places()
    answer()
    await expect(link).toHaveClass(/hero__live--on/)
    await expect(page.locator(byData('public-live-off'))).toBeHidden()
    expect(await places()).toEqual(before)
  })
}

test('no auction runs: the link stays quiet', async ({ page }) => {
  await open(page, { [`GET ${base}/live`]: publicLive({ state: 'none', auction: undefined }) })
  await expect(page.locator(byData('public-live-off'))).toBeVisible()
  await expect(page.locator(byData('public-live-link'))).not.toHaveClass(/hero__live--on/)
})
