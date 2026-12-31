/**
 * Settings on a phone (UX-29): a list of sections with one open at a time. Links open their
 * section, Back returns to the list, and nothing typed is lost on the way.
 */
import { expect, test, type Page } from '@playwright/test'
import { auctionStates, serverTime, settingsRoutes } from './fixtures'
import { mockApi, mockRealtime } from './mockApi'

const byData = (name: string) => `[data-test="${name}"]`
const list = (page: Page) => page.locator(byData('settings-list'))
const link = (page: Page, id: string) => list(page).locator(`[data-section="${id}"]`)
const back = (page: Page) => page.locator(byData('settings-back'))
const cards = (page: Page) => page.locator('.settings__card:visible')

test.beforeEach(async ({ page }) => {
  await mockApi(page, settingsRoutes)
  await mockRealtime(page, serverTime, auctionStates)
})

test('opens with the list; a section is one page of its own', async ({ page }) => {
  await page.goto('/settings')
  await expect(list(page).getByRole('link')).toHaveCount(12)
  await expect(cards(page)).toHaveCount(0)

  await link(page, 'hotkeys').click()
  await expect(page).toHaveURL(/#hotkeys$/)
  await expect(cards(page)).toHaveCount(1)
  // Screen readers hear where they are, and the section starts at its top.
  await expect(page.locator('#settings-hotkeys')).toBeFocused()
  expect(await page.evaluate(() => window.scrollY)).toBe(0)

  await back(page).click()
  await expect(link(page, 'hotkeys')).toBeFocused()
  await expect(link(page, 'hotkeys')).toBeInViewport()
  await expect(page).toHaveURL(/\/settings$/)
})

test('keeps unsaved edits between sections, with the save bar at hand', async ({ page }) => {
  await page.goto('/settings')
  await link(page, 'timer').click()
  const step = page.locator(`input${byData('settings-step')}`)
  await step.fill('0:30')
  const save = page.locator(byData('settings-save'))
  await expect(save).toBeInViewport({ ratio: 1 })

  await page.goBack()
  await expect(link(page, 'timer').locator('.a-badge')).toBeVisible()
  await expect(link(page, 'wheel').locator('.a-badge')).toHaveCount(0)
  await expect(save).toBeInViewport({ ratio: 1 })

  // A section after the draft's own ones too: the bar stays at the bottom of the screen.
  await link(page, 'public').click()
  await expect(save).toBeInViewport({ ratio: 1 })
  await page.goBack()
  await link(page, 'timer').click()
  await expect(step).toHaveValue('0:30')

  // What cannot be saved is shown, wherever it is.
  await step.fill('nonsense')
  await page.goBack()
  await save.click()
  await expect(page).toHaveURL(/#timer$/)
  await expect(step).toBeVisible()
})

test('a link opens its section, and Back still leads to the list', async ({ page }) => {
  await page.goto('/history')
  // The way back from connecting Twitch: the result is taken out of the address meanwhile.
  await page.goto('/settings?twitch=connected#twitch')
  await expect(page.locator('#twitch')).toBeVisible()
  await expect(cards(page)).toHaveCount(1)
  await expect(page).toHaveURL(/\/settings#twitch$/)
  await expect(page.locator('.a-toast')).toHaveCount(1)

  await page.goBack()
  await expect(list(page)).toBeVisible()
  await expect(page).toHaveURL(/\/settings$/)
  await page.goForward()
  await expect(page.locator('#twitch')).toBeVisible()

  // A reload does not put a second list under it.
  await page.reload()
  await expect(page.locator('#twitch')).toBeVisible()
  await back(page).click()
  await expect(list(page)).toBeVisible()
  await page.goBack()
  await expect(page).toHaveURL(/\/history$/)
})

test('a wide screen keeps the one long page and scrolls to the linked section', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto('/settings#moderators')
  await expect(page.locator('#moderators')).toBeInViewport()
  await expect(list(page)).toHaveCount(0)
  expect(await cards(page).count()).toBeGreaterThan(10)
})
