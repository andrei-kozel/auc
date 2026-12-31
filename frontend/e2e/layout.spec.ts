/**
 * Phone layout at 360 × 740 (M5-12, m5-design §10.2): every page that has to work on a phone,
 * in English and Russian (the Playwright projects), with the API mocked. Asserts no sideways
 * scroll, touch targets one can hit, and no cut-off text; keeps a screenshot of each page.
 */
import { writeFile } from 'node:fs/promises'
import { expect, test, type Page } from '@playwright/test'
import {
  adminRequestId,
  adminRoutes,
  adminUserId,
  auctionStates,
  checkedStates,
  handle,
  moderatorRoutes,
  privacyRoutes,
  publicAuctionId,
  publicRoutes,
  serverTime,
  settingsRoutes,
  signedInRoutes,
  spunWheelRoutes,
  viewerId,
  wheelRoutes,
} from './fixtures'
import type { AuctionState } from '@/shared/api/generated/dto'
import { expectGoodLayout, expectWholeRows, measureLayout, settle } from './layoutChecks'
import { mockApi, mockRealtime, serveAdminHtml, type ApiRoutes } from './mockApi'

const width = 360

interface Scenario {
  name: string
  path: string
  routes: ApiRoutes
  /** Snapshots of the auctions; the usual ones unless given. */
  states?: Record<string, AuctionState>
  /** Shown once the page has its data. */
  ready: string
  /** Steps after that (open a tab), before measuring. */
  act?: (page: Page) => Promise<void>
  admin?: boolean
}

const byData = (name: string) => `[data-test="${name}"]`

/** Opens a tab by its place: its name depends on the language. */
const openTab = (n: number, ready: string) => async (page: Page) => {
  await page.getByRole('tab').nth(n).click()
  await expect(page.locator(ready).first()).toBeVisible()
}

const publicPage = `/@${handle}`
const modPage = `/mod/${handle}`

const scenarios: Scenario[] = [
  {
    name: 'public history',
    path: publicPage,
    routes: publicRoutes,
    ready: byData('public-auction'),
  },
  {
    name: 'public history, participants',
    path: publicPage,
    routes: publicRoutes,
    ready: byData('public-auction'),
    act: openTab(1, byData('participant-name')),
  },
  {
    name: 'public history, popular lots',
    path: publicPage,
    routes: publicRoutes,
    ready: byData('public-auction'),
    act: openTab(2, byData('popular-name')),
  },
  {
    name: 'public history, report form',
    path: publicPage,
    routes: publicRoutes,
    ready: byData('public-auction'),
    act: async (page) => {
      await page.locator(byData('footer-report')).click()
      await expect(page.locator(byData('report-form'))).toBeVisible()
    },
  },
  {
    name: 'public auction',
    path: `${publicPage}/auctions/${publicAuctionId}`,
    routes: publicRoutes,
    ready: byData('detail-lot'),
  },
  {
    name: 'public live board',
    path: `${publicPage}/live`,
    routes: publicRoutes,
    ready: byData('live-lot'),
  },
  { name: 'privacy', path: '/privacy', routes: privacyRoutes, ready: byData('privacy-form') },
  {
    name: 'privacy status',
    path: '/privacy/status#id=r-1&k=token',
    routes: privacyRoutes,
    ready: byData('status-ready'),
  },
  {
    name: 'dashboard',
    path: '/dashboard',
    routes: signedInRoutes,
    ready: byData('winner-row'),
  },
  {
    name: 'dashboard viewer',
    path: `/dashboard/viewers/${viewerId}`,
    routes: signedInRoutes,
    ready: byData('viewer-bid'),
  },
  {
    name: 'moderator, queue',
    path: modPage,
    routes: moderatorRoutes,
    ready: byData('bid-card'),
  },
  {
    name: 'moderator, queue with AI checks',
    path: modPage,
    routes: moderatorRoutes,
    states: checkedStates,
    ready: byData('bid-check'),
  },
  {
    name: 'moderator, AI reasons open',
    path: modPage,
    routes: moderatorRoutes,
    states: checkedStates,
    ready: byData('bid-check'),
    act: async (page) => {
      const toggles = page.locator(byData('check-toggle'))
      // Folded on a phone until asked for.
      await expect(page.locator(byData('check-reasons')).first()).toBeHidden()
      for (let i = 0; i < (await toggles.count()); i++) await toggles.nth(i).click()
      await expect(page.locator(byData('check-reasons')).first()).toBeVisible()
    },
  },
  {
    name: 'moderator, AI score',
    path: modPage,
    routes: moderatorRoutes,
    states: checkedStates,
    ready: byData('bid-check'),
    act: async (page) => {
      // Behind "⋯" of a bid whose check is done (the first one is still being checked).
      await page.locator(byData('bid-more')).nth(1).click()
      await page.locator(byData('check-set-score')).first().click()
      await expect(page.locator(byData('check-score-10'))).toBeVisible()
    },
  },
  {
    name: 'moderator, only rejected bids',
    path: modPage,
    routes: moderatorRoutes,
    states: checkedStates,
    ready: byData('bid-check'),
    act: async (page) => {
      await page
        .locator(`${byData('queue-filter')} [role="radio"]`)
        .nth(2)
        .click()
      await expect(page.locator(byData('bid-card'))).toHaveCount(1)
    },
  },
  {
    name: 'moderator, lots',
    path: modPage,
    routes: moderatorRoutes,
    ready: byData('bid-card'),
    act: openTab(1, byData('phone-lot-name')),
  },
  {
    name: 'moderator, log',
    path: modPage,
    routes: moderatorRoutes,
    ready: byData('bid-card'),
    act: openTab(2, '.log__entry, [data-test^="log-entry-"]'),
  },
  {
    name: 'moderator, team',
    path: modPage,
    routes: moderatorRoutes,
    ready: byData('bid-card'),
    act: openTab(3, byData('team-permissions')),
  },
  {
    name: 'moderator who streams, queue',
    path: modPage,
    routes: signedInRoutes,
    ready: byData('bid-card'),
  },
  {
    name: 'moderator dashboard',
    path: `${modPage}/dashboard`,
    routes: moderatorRoutes,
    ready: byData('winner-row'),
  },
  {
    name: 'settings',
    path: '/settings',
    routes: settingsRoutes,
    ready: byData('settings-list'),
  },
  ...[
    'timer',
    'display',
    'types',
    'wheel',
    'bids',
    'twitch',
    'moderators',
    'public',
    'hotkeys',
  ].map((id) => ({
    name: `settings, ${id}`,
    path: `/settings#${id}`,
    routes: settingsRoutes,
    ready: `#${id}`,
  })),
  {
    name: 'settings, AI rules',
    path: '/settings#ai',
    routes: settingsRoutes,
    ready: byData('ai-rule'),
    act: async (page) => {
      await page.locator(byData('ai-rule-add')).click()
      await expect(page.locator(byData('draft-save'))).toBeVisible()
      await expect(page.locator(byData('ai-rule'))).toHaveCount(3)
    },
  },
  {
    name: 'wheel',
    path: '/wheel?source=own',
    routes: spunWheelRoutes,
    ready: byData('wheel-spin'),
  },
  {
    name: 'settings, profile menu',
    path: '/settings',
    routes: settingsRoutes,
    ready: byData('settings-list'),
    act: async (page) => {
      await page.locator(byData('profile-menu')).click()
      await expect(page.locator('[role="dialog"] a[href="/account"]')).toBeVisible()
    },
  },
  { name: 'admin home', path: '/', routes: adminRoutes, ready: '.home', admin: true },
  {
    name: 'admin users',
    path: '/users',
    routes: adminRoutes,
    ready: '.users',
    act: async (page) => {
      await page.getByRole('searchbox').fill('the_longest')
      await page.getByRole('button', { name: 'Search' }).click()
      await expect(page.getByRole('table')).toBeVisible()
    },
    admin: true,
  },
  {
    name: 'admin user',
    path: `/users/${adminUserId}`,
    routes: adminRoutes,
    ready: '.user__head',
    admin: true,
  },
  {
    name: 'admin reports',
    path: '/reports',
    routes: adminRoutes,
    ready: 'tbody .a-badge',
    admin: true,
  },
  {
    name: 'admin privacy requests',
    path: '/privacy',
    routes: adminRoutes,
    ready: 'tbody a',
    admin: true,
  },
  {
    name: 'admin privacy request',
    path: `/privacy/${adminRequestId}`,
    routes: adminRoutes,
    ready: byData('execute'),
    admin: true,
  },
  {
    name: 'admin features',
    path: '/features',
    routes: adminRoutes,
    ready: byData('import-progress'),
    admin: true,
  },
  { name: 'admin audit log', path: '/audit', routes: adminRoutes, ready: 'tbody td', admin: true },
]

for (const scenario of scenarios) {
  // The admin area is English only.
  const details = { tag: scenario.admin ? ['@english'] : [] }
  test(scenario.name, details, async ({ page }, testInfo) => {
    const errors: string[] = []
    page.on('pageerror', (error) => errors.push(String(error)))
    const api = await mockApi(page, scenario.routes)
    await mockRealtime(page, serverTime, scenario.states ?? auctionStates)
    if (scenario.admin) await serveAdminHtml(page)

    await page.goto(scenario.path)
    await expect(page.locator(scenario.ready).first()).toBeVisible()
    await scenario.act?.(page)
    await settle(page)

    const report = await measureLayout(page, width)
    const screenshot = testInfo.outputPath(`${scenario.name.replace(/\W+/g, '-')}.png`)
    await page.screenshot({ path: screenshot, fullPage: true })
    await testInfo.attach('screenshot', { path: screenshot, contentType: 'image/png' })
    const measured = testInfo.outputPath('layout.json')
    await writeFile(measured, JSON.stringify(report, null, 2))
    await testInfo.attach('layout', { path: measured, contentType: 'application/json' })

    expectGoodLayout(report, width)
    // The admin area is for a desk; its tables scroll sideways on a phone.
    if (!scenario.admin) await expectWholeRows(page)
    expect(api.unmocked, 'API calls without a fixture').toEqual([])
    expect(errors, 'uncaught errors').toEqual([])
  })
}

test('navigation bar: every destination is a full 44 px target', async ({ page }) => {
  await mockApi(page, settingsRoutes)
  await mockRealtime(page, serverTime, auctionStates)
  await page.goto('/settings')
  await expect(page.locator(byData('settings-list'))).toBeVisible()
  const targets = page.locator('nav.shell__rail :is(a, button):visible')
  // Six pages (Moderating included) and the profile menu.
  await expect(targets).toHaveCount(7)
  for (const box of await targets.evaluateAll((els) => els.map((el) => el.getBoundingClientRect())))
    expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44)
})

test('navigation bar: always at the bottom, never over the end of the page', async ({ page }) => {
  await mockApi(page, settingsRoutes)
  await mockRealtime(page, serverTime, auctionStates)
  await page.goto('/settings#timer')
  await expect(page.locator(byData('settings-initial'))).toBeVisible()
  const bar = page.locator('nav.shell__rail')
  const box = async (selector: string) => (await page.locator(selector).boundingBox())!
  const atBottom = async () => {
    const { y, height } = (await bar.boundingBox())!
    expect(y + height).toBe(740)
    return y
  }
  await atBottom()

  // The unsaved-changes bar floats above it, not behind it.
  await page.locator(`input${byData('settings-step')}`).fill('0:30')
  await expect(page.locator('.settings__savebar')).toBeVisible()
  const save = await box('.settings__savebar')
  expect(save.y + save.height).toBeLessThanOrEqual(await atBottom())

  // On top of the page's end, the bar included.
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight))
  await expect(page.locator('#timer .setting-row').last()).toBeInViewport({ ratio: 1 })
  const last = await box('.settings__savebar')
  expect(last.y + last.height).toBeLessThanOrEqual(await atBottom())

  // Its menu opens upwards, in full view.
  await page.locator(byData('profile-menu')).click()
  await expect(page.locator('[role="dialog"] a[href="/account"]')).toBeInViewport({ ratio: 1 })
})

test('wheel: nothing moves when a result comes, opens or closes', async ({ page }) => {
  // The wide page; a phone's is in wheelPhone.spec.ts.
  await page.setViewportSize({ width: 1360, height: 900 })
  await mockRealtime(page, serverTime, auctionStates)
  const boxes = async () => {
    // The texts are as wide as their font: it has to be there.
    await settle(page)
    const list = []
    for (const name of ['wheel-source', 'wheel-settings-open', 'wheel-show-result', 'wheel-spin'])
      list.push(await page.locator(byData(name)).boundingBox())
    list.push(await page.locator('.wheel__stage-card').boundingBox())
    return list
  }
  const result = page.locator(byData('wheel-show-result'))

  await mockApi(page, wheelRoutes)
  await page.goto('/wheel?source=own')
  await expect(result).toBeDisabled()
  const before = await boxes()

  await page.unrouteAll()
  await mockApi(page, spunWheelRoutes)
  await page.reload()
  await expect(result).toBeEnabled()
  expect(await boxes()).toEqual(before)

  await result.click()
  await expect(page.locator(byData('wheel-winner'))).toBeVisible()
  expect(await boxes()).toEqual(before)

  await page.keyboard.press('Escape')
  await expect(page.locator(byData('wheel-winner'))).toBeHidden()
  await expect(result).toBeFocused()
  expect(await boxes()).toEqual(before)
})

test('settings: the section links stay in one row on top and follow the scrolling', async ({
  page,
}) => {
  await mockApi(page, settingsRoutes)
  await mockRealtime(page, serverTime, auctionStates)
  // A tablet: a phone has a list of sections instead (e2e/settingsPhone.spec.ts).
  await page.setViewportSize({ width: 800, height: 740 })
  await page.goto('/settings')
  await expect(page.locator(byData('settings-initial'))).toBeVisible()
  const nav = page.locator(byData('settings-sections'))
  const link = (id: string) => nav.locator(`a[href="#${id}"]`)
  expect((await nav.boundingBox())!.height).toBeLessThanOrEqual(64)
  await expect(link('timer')).toHaveAttribute('aria-current', 'true')

  // By hand: the bar sticks, marks the section on screen and brings its link into view.
  await page.locator('#hotkeys').evaluate((el) => {
    window.scrollTo(0, el.getBoundingClientRect().top + window.scrollY - 90)
  })
  await expect(link('hotkeys')).toHaveAttribute('aria-current', 'true')
  await expect(link('hotkeys')).toBeInViewport({ ratio: 1 })
  expect((await nav.boundingBox())!.y).toBe(0)

  // By link: the heading is not hidden under the bar, and the chosen link is the marked one even
  // when its section is too close to the end of the page to reach the top.
  await link('account').click()
  await expect(link('account')).toHaveAttribute('aria-current', 'true')
  await nav
    .locator('div')
    .first()
    .evaluate((el) => el.scrollTo(0, 0))
  await link('display').click()
  await expect(link('display')).toHaveAttribute('aria-current', 'true')
  const bar = (await nav.boundingBox())!
  const heading = (await page.locator('#settings-display').boundingBox())!
  expect(heading.y).toBeGreaterThanOrEqual(bar.y + bar.height)
})
