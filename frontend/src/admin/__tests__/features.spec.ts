import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { deferred, json, mockApi, type Handler } from '@/__tests__/fetchMock'
import type { AdminFeatures } from '@/shared/api/generated/dto'

import { adminFeatures, adminImport } from '../__fixtures__/features'
import { usd } from '../format'
import FeaturesView from '../views/FeaturesView.vue'

let wrapper: VueWrapper | undefined
let visibility: DocumentVisibilityState

beforeEach(() => {
  vi.useFakeTimers()
  visibility = 'visible'
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility)
})
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

function show(state: DocumentVisibilityState) {
  visibility = state
  document.dispatchEvent(new Event('visibilitychange'))
}

/** Mounts the page on `current()`, asked anew for every read. */
async function open(current: () => AdminFeatures, routes: Record<string, Handler> = {}) {
  const api = mockApi({
    'GET /admin/api/features': () => json(200, current()),
    ...routes,
  })
  wrapper = mount(FeaturesView, {
    attachTo: document.body.appendChild(document.createElement('div')),
  })
  await flushPromises()
  const find = (name: string) => wrapper!.find(`[data-test="${name}"]`)
  const within = (source: string, name: string) =>
    find(`import-${source}`).find(`[data-test="${name}"]`)
  const reads = () => api.requests.filter((r) => r.method === 'GET').length
  const sent = () =>
    api.requests.filter((r) => r.method !== 'GET').map((r) => `${r.method} ${r.url}`)
  return { api, find, within, reads, sent }
}

describe('admin Features page (M6)', () => {
  it('shows the switches with who changed them and when, the providers and the spending', async () => {
    const { find } = await open(() => adminFeatures())
    const on = (name: string) => find(name).get('[role="switch"]').attributes('aria-checked')
    expect(on('feature-ai')).toBe('true')
    expect(on('feature-aiAutoRefund')).toBe('false')
    expect(find('changed-ai').text()).toMatch(/^Turned on 31\sDec\s2026.* by Andrei\.$/)
    expect(find('changed-aiAutoRefund').text()).toBe('Never changed.')
    expect(
      find('providers')
        .findAll('li')
        .map((li) => li.text()),
    ).toEqual(['Claude (Anthropic) (asked first)', 'OpenAI (backup)'])
    expect(find('spending').text()).toBe('$1.25 of $5.00')
    expect(find('no-provider').exists()).toBe(false)
    expect([usd(0), usd(400), usd(5_000_000)]).toEqual(['$0.00', '$0.0004', '$5.00'])
  })

  it('says clearly that no provider has a key', async () => {
    const { find } = await open(() => adminFeatures({ providers: [] }))
    expect(find('no-provider').text()).toContain('ANTHROPIC_API_KEY or OPENAI_API_KEY')
  })

  it('switches at once, without asking', async () => {
    const { find, api } = await open(() => adminFeatures(), {
      'PUT /admin/api/features/aiAutoRefund': () =>
        json(200, adminFeatures({ features: [{ name: 'aiAutoRefund', on: true }] })),
    })
    await find('feature-aiAutoRefund').get('[role="switch"]').trigger('click')
    await flushPromises()
    expect(api.requests[1]?.body).toEqual({ on: true })
    expect(find('feature-aiAutoRefund').get('[role="switch"]').attributes('aria-checked')).toBe(
      'true',
    )
  })

  it('keeps the switch where it was when the change fails', async () => {
    const { find } = await open(() => adminFeatures(), {
      'PUT /admin/api/features/ai': () => json(500, { code: 'internal', message: 'broken' }),
    })
    await find('feature-ai').get('[role="switch"]').trigger('click')
    await flushPromises()
    expect(find('feature-ai').get('[role="switch"]').attributes('aria-checked')).toBe('true')
    expect(wrapper!.get('[role="alert"]').text()).toContain('broken')
  })

  it('names the missing setting of an import that is not ready', async () => {
    const { within } = await open(() =>
      adminFeatures({
        imports: [
          adminImport('wikidata', { ready: false }),
          adminImport('steam', { ready: false }),
        ],
      }),
    )
    expect(within('wikidata', 'import-missing').text()).toContain('CATALOG_CONTACT_URL')
    expect(within('steam', 'import-missing').text()).toContain('STEAM_API_KEY')
    expect(within('steam', 'import-start').attributes('disabled')).toBeDefined()
  })

  it('asks before the Wikidata import, and starts Steam at once', async () => {
    const running = (source: string) =>
      json(200, adminFeatures({ imports: [adminImport(source, { state: 'queued' })] }))
    const { within, sent } = await open(() => adminFeatures(), {
      'POST /admin/api/imports/wikidata/start': () => running('wikidata'),
      'POST /admin/api/imports/steam/start': () => json(200, adminFeatures()),
    })
    await within('steam', 'import-start').trigger('click')
    await flushPromises()
    expect(sent()).toEqual(['POST /admin/api/imports/steam/start'])

    await within('wikidata', 'import-start').trigger('click')
    await flushPromises()
    expect(sent()).toHaveLength(1)
    const dialog = document.querySelector('[role="dialog"]')
    expect(dialog?.textContent).toContain('one to three hours')
    expect(dialog?.textContent).toContain('550 MB')
    dialog?.querySelector<HTMLElement>('[data-test="import-confirm"]')?.click()
    await flushPromises()
    expect(sent()[1]).toBe('POST /admin/api/imports/wikidata/start')
    expect(within('wikidata', 'import-state').text()).toBe('Waiting to start')
  })

  it('shows the progress, and continues or stops', async () => {
    const { within, sent } = await open(
      () =>
        adminFeatures({
          imports: [
            adminImport('wikidata', { state: 'running', done: 12_000, total: 395_475 }),
            adminImport('steam', { state: 'stopped', done: 50, titles: 40 }),
          ],
        }),
      { 'POST /admin/api/imports/wikidata/stop': () => json(200, adminFeatures()) },
    )
    expect(within('wikidata', 'import-progress').text()).toBe('12,000 of 395,475 titles read')
    expect(within('steam', 'import-progress').text()).toBe('50 titles read')
    expect(within('steam', 'import-start').text()).toBe('Continue')
    expect(within('steam', 'import-facts').text()).toContain('40 titles')
    expect(within('steam', 'import-facts').text()).toContain('Last finished: never.')
    await within('wikidata', 'import-stop').trigger('click')
    await flushPromises()
    expect(sent()).toEqual(['POST /admin/api/imports/wikidata/stop'])
  })

  it('reads again when a start is answered without a body', async () => {
    let state = 'idle'
    const { within, reads } = await open(
      () => adminFeatures({ imports: [adminImport('steam', { state })] }),
      {
        'POST /admin/api/imports/steam/start': () => {
          state = 'queued'
          return new Response(null, { status: 202 })
        },
      },
    )
    await within('steam', 'import-start').trigger('click')
    await flushPromises()
    expect(reads()).toBe(2)
    expect(within('steam', 'import-state').text()).toBe('Waiting to start')
  })

  it('polls only while an import moves and the page is visible', async () => {
    let state = 'idle'
    const { reads } = await open(() =>
      adminFeatures({ imports: [adminImport('steam', { state })] }),
    )
    await vi.advanceTimersByTimeAsync(60_000)
    expect(reads()).toBe(1)
    wrapper?.unmount()

    state = 'running'
    const second = await open(() => adminFeatures({ imports: [adminImport('steam', { state })] }))
    await vi.advanceTimersByTimeAsync(8_500)
    expect(second.reads()).toBe(3)
    show('hidden')
    await vi.advanceTimersByTimeAsync(60_000)
    expect(second.reads()).toBe(3)
    show('visible')
    await flushPromises()
    expect(second.reads()).toBe(4)
    state = 'idle'
    await vi.advanceTimersByTimeAsync(60_000)
    expect(second.reads()).toBe(5)
    state = 'running'
    wrapper?.unmount()
    await vi.advanceTimersByTimeAsync(60_000)
    expect(second.reads()).toBe(5)
  })

  it('drops a poll that was out while a switch changed', async () => {
    const slow = deferred<Response>()
    let polls = 0
    const running = [adminImport('steam', { state: 'running' })]
    const { find } = await open(() => adminFeatures(), {
      'GET /admin/api/features': () => {
        polls += 1
        return polls === 2 ? slow.promise : json(200, adminFeatures({ imports: running }))
      },
      'PUT /admin/api/features/ai': () =>
        json(200, adminFeatures({ features: [{ name: 'ai', on: false }], imports: running })),
    })
    await vi.advanceTimersByTimeAsync(4_000)
    await find('feature-ai').get('[role="switch"]').trigger('click')
    await flushPromises()
    slow.resolve(json(200, adminFeatures({ imports: running })))
    await flushPromises()
    expect(find('feature-ai').get('[role="switch"]').attributes('aria-checked')).toBe('false')
  })
})
