/**
 * Rows of buttons never break by accident (UX-27): the streamer's board with its menus, sheets and
 * dialogs, and the wheel's result, at 320, 360 and 390 px in both languages. The pages of
 * layout.spec.ts are checked there, each right after its own layout.
 */
import { expect, test, type Page } from '@playwright/test'
import type { SaveList } from '@/shared/api/generated/dto'
import {
  boardAuctionId,
  boardRoutes,
  boardState,
  serverTime,
  spunWheelRoutes,
  wheelRoutes,
} from './fixtures'
import { brokenRows, expectWholeRows, measureLayout, phoneWidths, settle } from './layoutChecks'
import { mockApi, mockRealtime, type ApiRoutes } from './mockApi'

const byData = (name: string) => `[data-test="${name}"]`

const save = (id: string, kind: string, name: string) => ({
  id,
  kind,
  name,
  auctionType: 'games',
  typeLabel: '',
  lotCount: 12,
  total: 1_250_000,
  createdAt: '2026-09-16T12:00:00Z',
  updatedAt: '2026-09-16T12:00:00Z',
})
const saves: SaveList = {
  items: [
    save('s-1', 'named', 'Большой новогодний аукцион: игры, в которые мы так и не поиграли'),
    save('s-2', 'autosave', 'Friday'),
  ],
}
const routes: ApiRoutes = { ...boardRoutes, 'GET /api/v1/saves': saves }

/** Hooks to press one after the other; `tab N` opens a tab of the board, `hook N`
 * presses the Nth of several. */
type Steps = string[]
const screens: { name: string; steps: Steps; ready: string }[] = [
  { name: 'bids', steps: [], ready: 'bid-card' },
  { name: 'lots', steps: ['tab 1'], ready: 'phone-lot-name' },
  { name: 'log', steps: ['tab 2'], ready: 'event-log' },
  { name: 'new auction', steps: ['top-more', 'top-new-auction'], ready: 'new-auction-submit' },
  { name: 'end auction', steps: ['top-more', 'top-end-auction'], ready: 'end-confirm' },
  { name: 'rename', steps: ['top-more', 'auction-rename'], ready: 'prompt-submit' },
  { name: 'auction type', steps: ['top-more', 'auction-type'], ready: 'auction-type-form' },
  { name: 'add a bid', steps: ['queue-add-toggle'], ready: 'queue-add-submit' },
  { name: 'set the timer', steps: ['phone-timer-more', 'phone-timer-set'], ready: 'prompt-submit' },
  { name: 'split a bid', steps: ['bid-more', 'bid-split'], ready: 'split-apply' },
  { name: 'AI score', steps: ['bid-more 2', 'check-set-score'], ready: 'check-score-10' },
  { name: 'import', steps: ['tab 1', 'tools-more', 'tools-import'], ready: 'import-submit' },
  { name: 'saves', steps: ['tab 1', 'tools-more', 'tools-saves'], ready: 'save-load' },
  {
    name: 'saves, loading one',
    steps: ['tab 1', 'tools-more', 'tools-saves', 'save-load'],
    ready: 'save-load-append',
  },
  {
    name: 'saves, deleting one',
    steps: ['tab 1', 'tools-more', 'tools-saves', 'save-more', 'save-delete'],
    ready: 'save-confirm-delete',
  },
  {
    name: 'clear the lots',
    steps: ['tab 1', 'tools-more', 'tools-clear'],
    ready: 'clear-confirm',
  },
  { name: 'add a lot', steps: ['tab 1', 'phone-add-lot'], ready: 'add-lot-submit' },
  {
    name: 'lock a lot',
    steps: ['tab 1', 'phone-lot-more', 'phone-lot-lock'],
    ready: 'lock-submit',
  },
  {
    name: 'merge lots',
    steps: ['tab 1', 'phone-lot-more', 'phone-lot-merge'],
    ready: 'merge-apply',
  },
  {
    name: 'delete a lot',
    steps: ['tab 1', 'phone-lot-more', 'phone-lot-delete'],
    ready: 'phone-lot-confirm-delete',
  },
]

async function press(page: Page, steps: Steps) {
  for (const step of steps) {
    if (step.startsWith('tab '))
      await page
        .getByRole('tab')
        .nth(Number(step.slice(4)))
        .click()
    else {
      const [hook = '', n = '1'] = step.split(' ')
      await page
        .locator(byData(hook))
        .nth(Number(n) - 1)
        .click()
    }
  }
}

for (const { name, steps, ready } of screens) {
  test(`board on a phone: ${name}`, async ({ page }, testInfo) => {
    await mockApi(page, routes)
    await mockRealtime(page, serverTime, { [boardAuctionId]: boardState })
    await page.goto('/')
    await expect(page.locator(byData('bid-card')).first()).toBeVisible()
    await press(page, steps)
    await expect(page.locator(byData(ready)).first()).toBeVisible()
    await expectWholeRows(page)
    await page.screenshot({ path: testInfo.outputPath('screen.png') })
    for (const width of phoneWidths) {
      await page.setViewportSize({ width, height: 740 })
      await settle(page)
      const report = await measureLayout(page, width)
      expect.soft(report.scrollWidth, report.overflowing.join('\n')).toBeLessThanOrEqual(width)
      expect.soft(report.badTargets, `touch targets at ${width} px`).toEqual([])
      expect.soft(report.clipped, `text cut off at ${width} px`).toEqual([])
    }
  })
}

test('wheel: its own list and the result', async ({ page }) => {
  await mockApi(page, spunWheelRoutes)
  await mockRealtime(page, serverTime)
  await page.goto('/wheel?source=own')
  await page.locator('.own__import summary').click()
  await expectWholeRows(page)
  await page.locator(byData('wheel-more')).click()
  await page.locator(byData('wheel-show-result')).click()
  await expect(page.locator(byData('wheel-result'))).toBeVisible()
  await expectWholeRows(page)
  await page.locator(byData('wheel-details')).click()
  await expect(page.locator(byData('wheel-winner'))).toBeVisible()
  await expectWholeRows(page)
})

for (const height of [720, 768, 900, 1080]) {
  test(`wheel: all of it is in a window ${height} px high`, async ({ page }) => {
    await page.setViewportSize({ width: 1360, height })
    await mockApi(page, wheelRoutes)
    await mockRealtime(page, serverTime)
    await page.goto('/wheel?source=own')
    await expect(page.locator('.wheel__stage canvas').first()).toBeVisible()
    await settle(page)
    const stage = (await page.locator('.wheel__stage').boundingBox())!
    expect(stage.y + stage.height).toBeLessThanOrEqual(height)
  })
}

test('the check sees a row that breaks, and not a stack', async ({ page }) => {
  await page.setContent(`<meta name="viewport" content="width=device-width">
    <style>div{display:flex;flex-wrap:wrap;gap:8px}button{width:130px}.wide button{width:100%}</style>
    <div class="row"><button>One</button><button>Two</button><button>Three</button></div>
    <div class="pair" style="width:200px"><button>One</button><button>Two</button></div>
    <div class="wide"><button>One</button><button>Two</button></div>`)
  await page.setViewportSize({ width: 320, height: 740 })
  expect(await brokenRows(page)).toEqual([
    '2+1 in .row: One | Two | Three',
    '1+1 in .pair: One | Two',
  ])
})
