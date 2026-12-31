/**
 * Desktop widths (SPEC: the streamer board is desktop-only): the board, the desktop moderator view
 * and settings with the longest texts the product allows, in English and Russian. What the phone
 * suite (layout.spec.ts) cannot see: tables that share their width, and lists that scroll inside
 * a page that must not.
 */
import { expect, test, type Page } from '@playwright/test'
import {
  boardAuctionId,
  boardRoutes,
  boardState,
  handle,
  historyRoutes,
  moderatedState,
  moderatorRoutes,
  serverTime,
  settingsRoutes,
} from './fixtures'
import type { AuctionState } from '@/shared/api/generated/dto'
import { measureLayout, settle } from './layoutChecks'
import { mockApi, mockRealtime, type ApiRoutes } from './mockApi'

test.use({ isMobile: false, hasTouch: false, deviceScaleFactor: 1 })

const byData = (name: string) => `[data-test="${name}"]`
const widths = [1024, 1280, 1360, 1440]

async function open(
  page: Page,
  path: string,
  options: { routes: ApiRoutes; state?: AuctionState; width: number; ready: string },
) {
  await page.setViewportSize({ width: options.width, height: 900 })
  await mockApi(page, options.routes)
  await mockRealtime(page, serverTime, options.state ? { [boardAuctionId]: options.state } : {})
  await page.goto(path)
  await expect(page.locator(options.ready).first()).toBeVisible()
  await settle(page)
}

const boards = [
  { name: 'board', path: '/', routes: boardRoutes, state: boardState },
  { name: 'moderator', path: `/mod/${handle}`, routes: moderatorRoutes, state: moderatedState },
]

for (const { name, path, routes, state } of boards) {
  test(`${name}: the queue scrolls in its panel, the page ends with its content`, async ({
    page,
  }) => {
    await open(page, path, { routes, state, width: 1360, ready: byData('check-score') })
    const { content, area, full } = await page.evaluate(() => {
      const scroll = document.querySelector('[data-test="queue-scroll"]')!
      return {
        content: document.querySelector('.board, .mod-board')!.getBoundingClientRect().bottom,
        area: scroll.scrollHeight - scroll.clientHeight,
        full: document.documentElement.scrollHeight,
      }
    })
    expect(area, 'the queue is longer than its panel').toBeGreaterThan(500)
    expect(full).toBeLessThanOrEqual(Math.max(900, content + 40))
  })

  for (const width of [1280, 1440]) {
    test(`${name}: long types and nicknames leave the lot names their room at ${width} px`, async ({
      page,
    }, testInfo) => {
      await open(page, path, { routes, state, width, ready: byData('lot-row') })
      await page.screenshot({ path: testInfo.outputPath(`${name}-${width}.png`) })
      const rows = await page.locator(byData('lot-row')).evaluateAll((els) =>
        els.map((row) => ({
          name: row.querySelector('.lot-row__name-cell')!.getBoundingClientRect().width,
          type: row.querySelector('.a-chip')!.getBoundingClientRect().width,
        })),
      )
      console.log(
        name,
        width,
        JSON.stringify(rows),
        await page
          .locator('thead th')
          .evaluateAll((e) => e.map((x) => Math.round(x.getBoundingClientRect().width))),
      )
      expect(rows).toHaveLength(3)
      for (const row of rows) {
        expect(row.name).toBeGreaterThanOrEqual(180)
        expect(row.type).toBeLessThanOrEqual(120)
      }
      // "+2" after a nickname that is cut.
      for (const more of await page.locator('.contrib__more').all()) {
        const box = (await more.boundingBox())!
        const cell = (await more.locator('xpath=ancestor::td').boundingBox())!
        expect(box.x + box.width).toBeLessThanOrEqual(cell.x + cell.width)
      }
      const report = await measureLayout(page, width)
      expect(report.clipped, 'text cut off without an ellipsis').toEqual([])
      expect(report.scrollWidth).toBeLessThanOrEqual(width)
    })
  }
}

for (const width of widths) {
  test(`settings: nothing sticks out at ${width} px`, async ({ page }, testInfo) => {
    await open(page, '/settings', { routes: settingsRoutes, width, ready: byData('game-format') })
    await page.locator(byData('game-format')).scrollIntoViewIfNeeded()
    await page.screenshot({ path: testInfo.outputPath(`settings-${width}.png`) })
    const report = await measureLayout(page, width)
    expect(report.scrollWidth, report.overflowing.join('\n')).toBeLessThanOrEqual(width)
    // Each name stays inside its group, whatever is around it.
    const out = await page.locator('.a-segmented').evaluateAll((groups) =>
      groups.flatMap((group) => {
        const right = group.getBoundingClientRect().right
        return [...group.children]
          .filter((item) => item.getBoundingClientRect().right > right + 0.5)
          .map((item) => item.textContent?.trim())
      }),
    )
    expect(out, 'choices that leave their control').toEqual([])
  })
}

test('history: a former type has its name, an exclusive its logo', async ({ page }, testInfo) => {
  for (const width of [360, 1440]) {
    await open(page, `/history/${boardAuctionId}`, {
      routes: historyRoutes,
      width,
      ready: byData('result-lot'),
    })
    await page.screenshot({ path: testInfo.outputPath(`history-${width}.png`), fullPage: true })
    await expect(page.getByText('type-4')).toHaveCount(0)
    await expect(page.locator(`${byData('result-lot')} ${byData('console-logo')}`)).toHaveCount(1)
    expect((await measureLayout(page, width)).scrollWidth).toBeLessThanOrEqual(width)
  }
})
