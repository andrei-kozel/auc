/**
 * What the UX review of the public pages, the dashboard, history and settings measured
 * (UX-08, 12, 14, 15, 25, 31): at 320 px, and while the data is on its way.
 */
import { expect, test, type Page } from '@playwright/test'
import {
  adminRequestId,
  adminRoutes,
  adminUserId,
  auctionStates,
  boardAuctionId,
  handle,
  historyRoutes,
  privacyRoutes,
  publicAuctionId,
  publicRoutes,
  serverTime,
  settingsRoutes,
  signedInRoutes,
  unsettledRoutes,
  viewerId,
} from './fixtures'
import { settle } from './layoutChecks'
import { mockApi, mockRealtime, serveAdminHtml, type ApiRoutes } from './mockApi'

const byData = (name: string) => `[data-test="${name}"]`

async function open(page: Page, path: string, routes: ApiRoutes, ready: string) {
  await mockApi(page, routes)
  await mockRealtime(page, serverTime, auctionStates)
  await page.goto(path)
  await expect(page.locator(ready).first()).toBeVisible()
  await settle(page)
}

test.describe('at 320 px', () => {
  test.use({ viewport: { width: 320, height: 740 } })

  const pages: [string, string, ApiRoutes, string][] = [
    ['privacy', '/privacy', privacyRoutes, byData('turnstile')],
    ['public page', `/@${handle}`, publicRoutes, byData('public-auction')],
    ['live page', `/@${handle}/live`, publicRoutes, byData('live-lot')],
    [
      'public auction',
      `/@${handle}/auctions/${publicAuctionId}`,
      publicRoutes,
      byData('detail-lot'),
    ],
    ['dashboard', '/dashboard', signedInRoutes, byData('winner-row')],
    ['auction result', `/history/${boardAuctionId}`, historyRoutes, byData('result-lot')],
    ['auction types', '/settings#types', settingsRoutes, byData('custom-type-add')],
    ['wheel settings', '/settings#wheel', settingsRoutes, '#wheel'],
    ['Twitch settings', '/settings#twitch', settingsRoutes, '#twitch'],
  ]
  for (const [name, path, routes, ready] of pages) {
    test(`${name}: the page does not slide sideways`, async ({ page }) => {
      await open(page, path, routes, ready)
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320)
    })
  }

  test('filter chips stay in one row', async ({ page }) => {
    await open(page, `/@${handle}`, publicRoutes, byData('public-auction'))
    const tops = await page
      .locator('.type-filter > *')
      .evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().top)))
    expect(tops).toHaveLength(7)
    expect(new Set(tops).size).toBe(1)
  })

  test('the report flag stands beside its lot, not under it', async ({ page }) => {
    await open(page, `/@${handle}/live`, publicRoutes, byData('live-lot'))
    const lots = page.locator(byData('live-lot'))
    for (const lot of await lots.all()) {
      const name = (await lot.locator('.lot__main').boundingBox())!
      const flag = (await lot.locator(byData('live-lot-report')).boundingBox())!
      expect(flag.x).toBeGreaterThanOrEqual(name.x + name.width)
      expect(flag.y).toBeLessThan(name.y + name.height)
    }
  })
})

/**
 * Rows of buttons that broke into lines by accident (UX-11). On purpose are only: one line, or
 * one button per line with all of them equally wide.
 */
function brokenRows(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const button = '.a-button, .a-icon-button'
    const shown = (el: Element) => el.checkVisibility() && el.getBoundingClientRect().width > 1
    return [...document.querySelectorAll('body *')].filter(shown).flatMap((row) => {
      const { display, flexDirection } = getComputedStyle(row)
      if (display.includes('grid') || (display.includes('flex') && flexDirection === 'column'))
        return []
      const items = [...row.children].filter(
        (el) => shown(el) && (el.matches(button) || el.querySelectorAll(button).length === 1),
      )
      // Cards that each have a button are a list, not a row of buttons.
      if (items.length < 2 || !items.some((el) => el.matches(button))) return []
      const lines: { bottom: number; count: number }[] = []
      const boxes = items.map((el) => el.getBoundingClientRect()).sort((a, b) => a.top - b.top)
      for (const box of boxes) {
        const line = lines.at(-1)
        if (line && box.top < line.bottom - 1) {
          line.count += 1
          line.bottom = Math.max(line.bottom, box.bottom)
        } else lines.push({ bottom: box.bottom, count: 1 })
      }
      if (lines.length < 2) return []
      const widths = boxes.map((box) => box.width)
      const stacked =
        lines.every((line) => line.count === 1) && Math.max(...widths) - Math.min(...widths) <= 1
      if (stacked) return []
      return [`${row.className}: ${items.map((el) => el.textContent?.trim()).join(' | ')}`]
    })
  })
}

test.describe('rows of buttons do not wrap by accident', () => {
  interface Screen {
    name: string
    path: string
    routes: ApiRoutes
    ready: string
    admin?: boolean
    act?: (page: Page) => Promise<void>
  }
  const click = (name: string) => async (page: Page) => {
    await page.locator(byData(name)).first().click()
    await expect(page.locator('[aria-modal="true"]')).toBeVisible()
    await settle(page)
  }
  const section = (id: string, routes = settingsRoutes): Screen => ({
    name: `settings, ${id}`,
    path: `/settings#${id}`,
    routes,
    ready: `#${id}`,
  })
  const screens: Screen[] = [
    {
      name: 'public page',
      path: `/@${handle}`,
      routes: publicRoutes,
      ready: byData('public-auction'),
    },
    {
      name: 'live page',
      path: `/@${handle}/live`,
      routes: publicRoutes,
      ready: byData('live-lot'),
    },
    {
      name: 'report',
      path: `/@${handle}/live`,
      routes: publicRoutes,
      ready: byData('live-lot'),
      act: click('live-lot-report'),
    },
    { name: 'privacy', path: '/privacy', routes: privacyRoutes, ready: byData('turnstile') },
    { name: 'dashboard', path: '/dashboard', routes: signedInRoutes, ready: byData('winner-row') },
    { name: 'viewer', path: `/dashboard/viewers/${viewerId}`, routes: signedInRoutes, ready: 'h1' },
    {
      name: 'auction result',
      path: `/history/${boardAuctionId}`,
      routes: historyRoutes,
      ready: byData('result-lot'),
    },
    { name: 'account', path: '/account', routes: settingsRoutes, ready: '.a-button-row' },
    ...['timer', 'types', 'wheel', 'bids', 'twitch', 'moderators', 'public', 'hotkeys'].map((id) =>
      section(id),
    ),
    {
      ...section('timer'),
      name: 'settings, save bar',
      act: async (page) => {
        await page.locator(`input${byData('settings-step')}`).fill('0:30')
        await expect(page.locator(byData('settings-save'))).toBeVisible()
      },
    },
    {
      ...section('twitch', unsettledRoutes),
      name: 'settings, disconnect Twitch',
      act: click('twitch-disconnect'),
    },
    { ...section('moderators'), name: 'settings, invite', act: click('invite-open') },
    {
      name: 'admin user',
      path: `/users/${adminUserId}`,
      routes: adminRoutes,
      ready: 'h1',
      admin: true,
    },
    {
      name: 'admin request',
      path: `/privacy/${adminRequestId}`,
      routes: adminRoutes,
      ready: 'h1',
      admin: true,
    },
  ]
  for (const screen of screens) {
    // The admin area is English only.
    test(screen.name, { tag: screen.admin ? ['@english'] : [] }, async ({ page }) => {
      if (screen.admin) await serveAdminHtml(page)
      await open(page, screen.path, screen.routes, screen.ready)
      await screen.act?.(page)
      for (const width of [320, 360, 390]) {
        await page.setViewportSize({ width, height: 740 })
        await settle(page)
        expect(await brokenRows(page), `${width} px`).toEqual([])
      }
    })
  }
})

test.describe('while the data loads', () => {
  const pages: [string, string, ApiRoutes, string][] = [
    ['public page', `/@${handle}`, publicRoutes, byData('public-auction')],
    ['live page', `/@${handle}/live`, publicRoutes, byData('live-lot')],
    ['settings list', '/settings', settingsRoutes, byData('settings-list')],
    ['a settings section', '/settings#wheel', settingsRoutes, '#wheel'],
    ['dashboard', '/dashboard', signedInRoutes, byData('winner-row')],
  ]
  for (const [name, path, routes, ready] of pages) {
    test(`${name}: nothing jumps`, async ({ page }) => {
      await mockApi(page, routes)
      await mockRealtime(page, serverTime, auctionStates)
      await page.route(
        (url) => url.pathname.startsWith('/api/'),
        async (route) => {
          await new Promise((resolve) => setTimeout(resolve, 200))
          await route.fallback()
        },
      )
      await page.addInitScript(() => {
        const seen = window as unknown as { shift: number }
        seen.shift = 0
        new PerformanceObserver((entries) => {
          for (const entry of entries.getEntries())
            seen.shift += (entry as unknown as { value: number }).value
        }).observe({ type: 'layout-shift', buffered: true })
      })
      await page.goto(path)
      await expect(page.locator(ready).first()).toBeVisible()
      await page.waitForLoadState('networkidle')
      const shift = await page.evaluate(() => (window as unknown as { shift: number }).shift)
      expect(shift).toBeLessThanOrEqual(0.1)
    })
  }
})
