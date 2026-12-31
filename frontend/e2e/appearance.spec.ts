/**
 * Fonts and theme as a real browser resolves them on the production build (docs/design-system.md):
 * Cyrillic is drawn in Onest and only then downloaded; public pages follow the device's theme,
 * the app is dark, from the first paint on.
 */
import { expect, test, type Page } from '@playwright/test'
import {
  publicAuctionDetail,
  publicAuctionList,
  publicLiveNone,
  publicStreamer,
} from '@/features/public/__fixtures__/public'
import { mockApi, type ApiRoutes } from './mockApi'

const base = 'GET /api/public/s/carlic_live'
/** A public page whose data is all Latin. */
const routes: ApiRoutes = {
  'GET /api/public/config': { turnstileSiteKey: '' },
  [base]: publicStreamer(),
  [`${base}/auctions`]: publicAuctionList(),
  [`${base}/auctions/a-1`]: publicAuctionDetail(),
  [`${base}/live`]: publicLiveNone(),
}

/** The font files the page asks for, by name without the build's hash. */
function watchFonts(page: Page): Set<string> {
  const fonts = new Set<string>()
  page.on('request', (request) => {
    const file = /\/([a-z-]+?)-[\w-]{8}\.woff2$/.exec(new URL(request.url()).pathname)
    if (file?.[1]) fonts.add(file[1])
  })
  return fonts
}

/** The families the browser really drew the element's text with. */
async function drawnWith(page: Page, selector: string): Promise<string[]> {
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('DOM.enable')
  await cdp.send('CSS.enable')
  const { root } = await cdp.send('DOM.getDocument')
  const { nodeId } = await cdp.send('DOM.querySelector', { nodeId: root.nodeId, selector })
  const { fonts } = await cdp.send('CSS.getPlatformFontsForNode', { nodeId })
  // The files' own names carry one end of an axis: "Outfit Thin", "DM Sans 9pt".
  return fonts.map((font) => font.familyName.replace(/ (Thin|9pt)$/, '')).sort()
}

const heading = '.hero__name'
/** Text in both scripts that every width shows: "Made with auc", "Сделано в auc". */
const text = '.public__made'

test.describe('fonts', { tag: '@english' }, () => {
  // A desktop browser measures every option of the language switch, "Русский" included.
  for (const screen of ['phone', 'desktop'] as const) {
    test.describe(screen, () => {
      if (screen === 'desktop') {
        test.use({ isMobile: false, hasTouch: false, viewport: { width: 1280, height: 800 } })
      }

      test(`an English page on a ${screen} does not download Onest`, async ({ page }) => {
        const fonts = watchFonts(page)
        await mockApi(page, routes)
        await page.goto('/@carlic_live')
        await expect(page.locator('[data-test="public-auction"]').first()).toBeVisible()
        await page.evaluate(() => document.fonts.ready)
        expect(await drawnWith(page, heading)).toEqual(['Outfit'])
        expect(await drawnWith(page, text)).toEqual(['DM Sans'])
        expect([...fonts].sort()).toEqual(['dm-sans-latin', 'outfit-latin'])
      })
    })
  }

  test.describe('in Russian', () => {
    test.use({ locale: 'ru-RU' })

    test('Cyrillic is Onest in both stacks, Latin stays as it was', async ({ page }) => {
      const fonts = watchFonts(page)
      await mockApi(page, { ...routes, [base]: publicStreamer({ displayName: 'Карлик Live' }) })
      await page.goto('/@carlic_live')
      await expect(page.locator(heading)).toHaveText('Карлик Live')
      await page.evaluate(() => document.fonts.ready)
      expect(await drawnWith(page, heading)).toEqual(['Onest', 'Outfit'])
      expect(await drawnWith(page, text)).toEqual(['DM Sans', 'Onest'])
      expect(await drawnWith(page, '.public__handle')).toEqual(['DM Sans'])
      expect([...fonts].sort()).toEqual(['dm-sans-latin', 'onest-cyrillic', 'outfit-latin'])
    })
  })
})

test.describe('theme', { tag: '@english' }, () => {
  const theme = (page: Page) => page.locator('html').getAttribute('data-theme')
  const stored = (page: Page) => page.evaluate(() => window.localStorage.getItem('auc.theme'))

  /** Every value data-theme has while the page loads, first paint included. */
  async function recordThemes(page: Page): Promise<() => Promise<string[]>> {
    await page.addInitScript(() => {
      const seen: string[] = []
      Object.assign(window, { seenThemes: seen })
      const look = () => {
        const value = document.documentElement?.dataset.theme
        // The body exists once something can be painted.
        if (value && document.body && seen.at(-1) !== value) seen.push(value)
      }
      new MutationObserver(look).observe(document, {
        attributes: true,
        childList: true,
        subtree: true,
      })
    })
    return () => page.evaluate(() => (window as unknown as { seenThemes: string[] }).seenThemes)
  }

  for (const colorScheme of ['light', 'dark'] as const) {
    test.describe(`on a ${colorScheme} device`, () => {
      test.use({ colorScheme })

      test('public pages follow it without a flash, the app is dark', async ({ page }) => {
        const themes = await recordThemes(page)
        await mockApi(page, routes)
        // Signed out: the app shows its login page.
        await page.route('**/api/v1/me', (route) =>
          route.fulfill({ status: 401, json: { code: 'unauthorized', message: 'x' } }),
        )

        await page.goto('/@carlic_live')
        await expect(page.locator(heading)).toBeVisible()
        expect(await themes()).toEqual([colorScheme])
        expect(await stored(page)).toBeNull()

        // Within the app, both ways.
        await page.evaluate(() => {
          window.history.pushState({}, '', '/login')
          window.dispatchEvent(new PopStateEvent('popstate', { state: {} }))
        })
        await expect(page).toHaveURL(/\/login$/)
        await expect.poll(() => theme(page)).toBe('dark')
        await page.goBack()
        await expect(page.locator(heading)).toBeVisible()
        expect(await theme(page)).toBe(colorScheme)
        expect(await stored(page)).toBeNull()

        // And the app opened directly.
        await page.goto('/login')
        await expect(page.locator('#app > *').first()).toBeVisible()
        expect(await themes()).toEqual(['dark'])
      })

      test('a stored choice wins', async ({ page }) => {
        const other = colorScheme === 'light' ? 'dark' : 'light'
        await page.addInitScript((value) => localStorage.setItem('auc.theme', value), other)
        const themes = await recordThemes(page)
        await mockApi(page, routes)
        await page.goto('/@carlic_live')
        await expect(page.locator(heading)).toBeVisible()
        expect(await themes()).toEqual([other])
        expect(await stored(page)).toBe(other)
      })
    })
  }
})
