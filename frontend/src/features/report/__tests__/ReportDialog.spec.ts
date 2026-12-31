import { afterEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, type VueWrapper } from '@vue/test-utils'
import { json, lastOf, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import ReportDialog from '../ReportDialog.vue'
import { turnstileScript } from '../turnstile'
import type { ReportTarget } from '@/features/public/report'
import { fakeTurnstile, resetReportForTests } from './turnstileFake'

const mounted: VueWrapper[] = []

afterEach(() => {
  for (const wrapper of mounted.splice(0)) wrapper.unmount()
  document.body.innerHTML = ''
  resetReportForTests()
  vi.unstubAllGlobals()
})

const lotTarget: ReportTarget = {
  kind: 'lot',
  auctionId: 'a-1',
  lotNumber: 3,
  text: 'Disco Elysium',
  nicknames: ['kira_m', 'viewer_one'],
}

async function open(target: ReportTarget, routes: Parameters<typeof mockApi>[0]) {
  const api = mockApi(routes)
  const view = await mountView(ReportDialog, '/@carlic_live/auctions/a-1', {
    attach: true,
    props: { handle: 'carlic_live', target, open: true },
  })
  mounted.push(view.wrapper)
  await flushPromises()
  return { ...view, requests: api.requests, page: new DOMWrapper(document.body) }
}

const config =
  (key = '1x00000000000000000000AA') =>
  () =>
    json(200, { turnstileSiteKey: key })

describe('ReportDialog (M5-07)', () => {
  it.each([
    [262, 'compact'],
    [299, 'flexible'],
  ])('asks Turnstile for a box that fits %i px (UX-31)', async (width, size) => {
    const spy = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(width)
    const turnstile = fakeTurnstile()
    await open(lotTarget, { 'GET /api/public/config': config() })
    expect(turnstile.render).toHaveBeenCalledWith(
      expect.any(HTMLElement),
      expect.objectContaining({ size }),
    )
    spy.mockRestore()
  })

  it('reports a nickname of a lot with category, message and the Turnstile token', async () => {
    const turnstile = fakeTurnstile()
    const { page, requests } = await open(lotTarget, {
      'GET /api/public/config': config(),
      'POST /api/v1/reports': () => json(202, { id: 'r-1' }),
    })
    expect(requests[0]?.credentials).toBe('omit')
    expect(turnstile.render).toHaveBeenCalledWith(
      expect.any(HTMLElement),
      expect.objectContaining({ sitekey: '1x00000000000000000000AA', language: 'en' }),
    )
    expect(page.text()).toContain('About the lot “Disco Elysium”')
    await page.get('[data-test="report-about"]').setValue('nickname:kira_m')
    await page.get('[data-test="report-category-offensive"]').setValue(true)
    await page.get('[data-test="report-message"]').setValue('  Slur in the nickname  ')
    await page.get('[data-test="report-form"]').trigger('submit')
    await flushPromises()
    expect(lastOf(requests)).toMatchObject({
      method: 'POST',
      url: '/api/v1/reports',
      body: {
        handle: 'carlic_live',
        targetKind: 'nickname',
        auctionId: 'a-1',
        lotNumber: 3,
        targetText: 'kira_m',
        category: 'offensive',
        message: 'Slur in the nickname',
        locale: 'en',
        turnstileToken: 'tok-1',
      },
    })
    expect(page.get('[data-test="report-sent"]').text()).toContain('Your report was sent.')
  })

  it('asks for a category before sending', async () => {
    fakeTurnstile()
    const { page, requests } = await open({ kind: 'page' }, { 'GET /api/public/config': config() })
    await page.get('[data-test="report-form"]').trigger('submit')
    await flushPromises()
    expect(page.text()).toContain('Choose what kind of problem it is.')
    expect(requests.filter((r) => r.method === 'POST')).toHaveLength(0)
  })

  it('a refused check asks for a new token and keeps the form', async () => {
    const turnstile = fakeTurnstile()
    const { page, requests } = await open(
      { kind: 'live' },
      {
        'GET /api/public/config': config(),
        'POST /api/v1/reports': () => json(400, { code: 'turnstile_failed', message: 'x' }),
      },
    )
    await page.get('[data-test="report-category-other"]').setValue(true)
    await page.get('[data-test="report-form"]').trigger('submit')
    await flushPromises()
    expect(lastOf(requests)?.body).toMatchObject({ targetKind: 'live', category: 'other' })
    expect(page.get('[data-test="report-error"]').text()).toContain('didn’t pass')
    expect(turnstile.reset).toHaveBeenCalledWith('w1')
    expect(page.find('[data-test="report-form"]').exists()).toBe(true)
  })

  it('says reports are off when the site key is empty, without loading Turnstile', async () => {
    const { page } = await open({ kind: 'page' }, { 'GET /api/public/config': config('') })
    expect(page.get('[data-test="report-off"]').text()).toContain('switched off')
    expect(document.head.querySelector(`script[src="${turnstileScript}"]`)).toBeNull()
  })

  it('loads the Turnstile script when the form opens', async () => {
    const { page } = await open({ kind: 'page' }, { 'GET /api/public/config': config() })
    const script = document.head.querySelector<HTMLScriptElement>(
      `script[src="${turnstileScript}"]`,
    )
    expect(script).not.toBeNull()
    const turnstile = fakeTurnstile()
    script!.onload?.(new Event('load'))
    await flushPromises()
    expect(turnstile.render).toHaveBeenCalledTimes(1)
    expect(page.find('[data-test="turnstile-failed"]').exists()).toBe(false)
  })

  it('links to the privacy form for personal data', async () => {
    fakeTurnstile()
    const { page } = await open({ kind: 'page' }, { 'GET /api/public/config': config() })
    expect(page.get('[data-test="report-privacy"]').attributes('href')).toBe(
      '/privacy?handle=carlic_live',
    )
  })
})
