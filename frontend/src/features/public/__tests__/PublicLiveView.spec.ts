import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json, mockFetch, type RecordedRequest } from '@/__tests__/fetchMock'
import PublicLiveView from '../PublicLiveView.vue'
import { publicLive, publicLiveNone } from '../__fixtures__/public'
import { mountPublic } from './publicHarness'

const url = '/api/public/s/carlic_live/live'

let hidden = false

beforeEach(() => {
  vi.useFakeTimers({
    toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'],
  })
  // The local clock is an hour ahead of the server: the timer must not care.
  vi.setSystemTime(Date.parse('2026-11-14T22:00:00Z'))
  hidden = false
  vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden)
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

/** Answers in order; the last answer repeats. */
function answers(...responses: (() => Response)[]) {
  let i = 0
  return mockFetch((request: RecordedRequest) => {
    expect(request.url).toBe(url)
    const next = responses[Math.min(i, responses.length - 1)]!
    i += 1
    return next()
  })
}

async function open() {
  const mounted = await mountPublic(PublicLiveView, '/@carlic_live/live', { handle: 'carlic_live' })
  await flushPromises()
  return mounted
}

async function advance(ms: number) {
  await vi.advanceTimersByTimeAsync(ms)
  await flushPromises()
}

describe('PublicLiveView (/@handle/live)', () => {
  it('shows lots, totals, chances and a timer from server time plus Age', async () => {
    answers(() => json(200, publicLive({ moreLots: 7 }), { ETag: '"a-41-1"', Age: '1' }))
    const { wrapper } = await open()
    expect(wrapper.get('[data-test="live-name"]').text()).toBe('Friday games night')
    const lots = wrapper.findAll('[data-test="live-lot"]')
    expect(lots).toHaveLength(2)
    expect(lots[0]?.get('[data-test="live-total"]').text()).toBe('5,400 pts')
    expect(lots[0]?.get('[data-test="live-chance"]').text()).toBe('54.00%')
    expect(wrapper.get('[data-test="live-more"]').text()).toBe('+7 more lots')
    // Server now = 21:00:00 + 1 s (Age); ends 21:05:00 → 4:59 left.
    expect(wrapper.get('[data-test="live-timer"]').text()).toContain('4:59')
    await advance(1000)
    expect(wrapper.get('[data-test="live-timer"]').text()).toContain('4:58')
    wrapper.unmount()
  })

  it('says "Name hidden" for a lot whose name an admin hid', async () => {
    const live = publicLive()
    live.lots[0] = { ...live.lots[0]!, name: '', nameHidden: true }
    answers(() => json(200, live))
    const { wrapper } = await open()
    const first = wrapper.findAll('[data-test="live-lot"]')[0]!
    expect(first.get('.lot__name').text()).toBe('Name hidden')
    expect(first.get('[data-test="live-lot-report"]').attributes('aria-label')).toContain(
      'Name hidden',
    )
    wrapper.unmount()
  })

  it('polls every 2 s with If-None-Match and keeps the snapshot on 304', async () => {
    const { requests } = answers(
      () => json(200, publicLive(), { ETag: '"a-41-1"' }),
      () => new Response(null, { status: 304 }),
    )
    const { wrapper } = await open()
    expect(requests).toHaveLength(1)
    await advance(2000)
    expect(requests).toHaveLength(2)
    expect(requests[1]?.headers['if-none-match']).toBe('"a-41-1"')
    expect(requests[1]?.credentials).toBe('omit')
    expect(wrapper.findAll('[data-test="live-lot"]')).toHaveLength(2)
    wrapper.unmount()
  })

  it('hides totals and chances when the response says so', async () => {
    answers(() =>
      json(
        200,
        publicLive({
          totalsHidden: true,
          chancesHidden: true,
          lots: [{ number: 1, name: 'Elden Ring', links: [], exclusive: 'xbox' }],
        }),
      ),
    )
    const { wrapper } = await open()
    expect(wrapper.find('[data-test="live-total"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="live-chance"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('doesn’t show totals')
    expect(wrapper.get('[data-test="console-logo"] svg').attributes('aria-label')).toBe(
      'Xbox exclusive',
    )
    wrapper.unmount()
  })

  it('says no auction is running and follows when one starts', async () => {
    answers(
      () => json(200, publicLiveNone()),
      () => json(200, publicLive()),
    )
    const { wrapper } = await open()
    expect(wrapper.get('[data-test="live-none"]').text()).toContain('No auction running')
    expect(wrapper.get('[data-test="live-none"] a').attributes('href')).toBe('/@carlic_live')
    await advance(2000)
    expect(wrapper.find('[data-test="live-none"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-test="live-lot"]')).toHaveLength(2)
    wrapper.unmount()
  })

  it('backs off to 10 s after a 5xx and keeps the last snapshot', async () => {
    const { requests } = answers(
      () => json(200, publicLive()),
      () => json(503, { code: 'unavailable', message: 'x' }),
      () => json(200, publicLive()),
    )
    const { wrapper } = await open()
    await advance(2000)
    expect(requests).toHaveLength(2)
    expect(wrapper.find('[data-test="live-stale"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-test="live-lot"]')).toHaveLength(2)
    await advance(9000)
    expect(requests).toHaveLength(2)
    await advance(1000)
    expect(requests).toHaveLength(3)
    expect(wrapper.find('[data-test="live-stale"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('stops for good on a private page', async () => {
    const { requests } = answers(() => json(404, { code: 'private', message: 'x' }))
    const { wrapper } = await open()
    expect(wrapper.text()).toContain('This page is private')
    await advance(60_000)
    expect(requests).toHaveLength(1)
    wrapper.unmount()
  })

  it('polls every 15 s while hidden, stops after 10 min hidden, and resumes when shown', async () => {
    const { requests } = answers(() => json(200, publicLive()))
    const { wrapper } = await open()
    hidden = true
    document.dispatchEvent(new Event('visibilitychange'))
    await advance(2000)
    const afterHide = requests.length
    await advance(15_000)
    expect(requests.length).toBe(afterHide + 1)
    await advance(10 * 60_000)
    const stoppedAt = requests.length
    await advance(5 * 60_000)
    expect(requests.length).toBe(stoppedAt)
    hidden = false
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(requests.length).toBe(stoppedAt + 1)
    wrapper.unmount()
  })
})
