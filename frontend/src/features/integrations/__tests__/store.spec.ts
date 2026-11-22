import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { disposeStores } from '@/__tests__/pinia'
import { flushPromises } from '@vue/test-utils'
import { deferred, json, mockApi, noContent } from '@/__tests__/fetchMock'
import { reloadThrottle } from '@/shared/lib/reloader'
import {
  emitAuctionAnnouncement,
  emitIntegrations,
  emitRedemptions,
  setRealtimeClient,
} from '@/shared/api/ws'
import { isApiError } from '@/shared/api/http'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import { twitchConnectUrl, useIntegrationsStore } from '../store'
import { pillOf, statusOf, twitchErrorText } from '../status'
import { rewardSet, twitchItem } from '../__fixtures__/integrations'

beforeEach(() => {
  reloadThrottle.ms = 0
  setActivePinia(createPinia())
  setRealtimeClient(createFakeRealtime())
})

afterEach(() => {
  reloadThrottle.ms = 500
  disposeStores()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
})

describe('integrations store (M3-01, M3-07)', () => {
  it('loads the list and exposes the Twitch connection', async () => {
    mockApi({
      'GET /api/v1/integrations': () =>
        json(200, { items: [twitchItem({ status: 'needs_reauth', unsettled: 4 })] }),
    })
    const store = useIntegrationsStore()
    await store.load()
    expect(store.connected).toBe(true)
    expect(store.needsReauth).toBe(true)
    expect(store.unsettled).toBe(4)
  })

  it('refetches on every `integrations` message, and the rewards while a screen shows them', async () => {
    let version = 1
    const { requests } = mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem({ version })] }),
      'GET /api/v1/integrations/twitch/rewards': () => json(200, rewardSet({ version })),
    })
    const store = useIntegrationsStore()
    await store.load()
    const release = store.watchRewards()
    await store.loadRewards()

    version = 2
    emitIntegrations(2)
    await flushPromises()
    expect(store.twitch?.version).toBe(2)
    expect(store.rewards?.version).toBe(2)

    release()
    // Same version again (e.g. only the unsettled count changed): the list still refetches.
    emitIntegrations(2)
    await flushPromises()
    const gets = requests.filter((r) => r.method === 'GET').map((r) => r.url)
    expect(gets).toEqual([
      '/api/v1/integrations',
      '/api/v1/integrations/twitch/rewards',
      '/api/v1/integrations',
      '/api/v1/integrations/twitch/rewards',
      '/api/v1/integrations',
    ])
  })

  it('refetches the unsettled count on `redemptions` and on an auction ending (review H9)', async () => {
    let unsettled = 0
    const { requests } = mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem({ unsettled })] }),
      'GET /api/v1/integrations/twitch/rewards': () => json(200, rewardSet()),
    })
    const store = useIntegrationsStore()
    // Nothing loaded yet: neither message loads anything.
    emitRedemptions()
    emitAuctionAnnouncement({ auctionId: 'a1', status: 'ended' })
    await flushPromises()
    expect(requests).toHaveLength(0)

    await store.load()
    store.watchRewards()
    await store.loadRewards()
    expect(store.unsettled).toBe(0)

    unsettled = 3 // the auction ended with three open redemptions
    emitAuctionAnnouncement({ auctionId: 'a1', status: 'ended' })
    await flushPromises()
    expect(store.unsettled).toBe(3)

    unsettled = 1 // two settled on /redemptions
    emitRedemptions()
    await flushPromises()
    expect(store.unsettled).toBe(1)

    // A new auction going live changes no count.
    emitAuctionAnnouncement({ auctionId: 'a2', status: 'live' })
    await flushPromises()
    // Only the list refetches: the rewards are not part of these messages.
    expect(requests.map((r) => r.url)).toEqual([
      '/api/v1/integrations',
      '/api/v1/integrations/twitch/rewards',
      '/api/v1/integrations',
      '/api/v1/integrations',
    ])
  })

  it('a message before anything was loaded loads the list once', async () => {
    const { requests } = mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }),
    })
    const store = useIntegrationsStore()
    emitIntegrations(5)
    await flushPromises()
    expect(store.status).toBe('ready')
    expect(requests).toHaveLength(1)
  })

  it('a message during a load reloads once more after it (review M2)', async () => {
    const answers = [deferred<Response>(), deferred<Response>(), deferred<Response>()]
    let calls = 0
    mockApi({ 'GET /api/v1/integrations': () => answers[calls++]!.promise })
    const store = useIntegrationsStore()
    const first = store.load()
    emitIntegrations(2) // reconnecting → active, while the first GET is out
    emitIntegrations(3)
    answers[0]!.resolve(json(200, { items: [twitchItem({ version: 1, status: 'reconnecting' })] }))
    await flushPromises()
    expect(calls).toBe(2)
    answers[1]!.resolve(json(200, { items: [twitchItem({ version: 3 })] }))
    await first
    await flushPromises()
    expect(calls).toBe(2)
    expect(store.twitch).toMatchObject({ version: 3, status: 'active' })
  })

  it('a GET answering after the listening switch saved does not flip it back (review M2)', async () => {
    const slow = deferred<Response>()
    let gets = 0
    mockApi({
      'GET /api/v1/integrations': () => {
        gets += 1
        return gets === 1 ? json(200, { items: [twitchItem()] }) : slow.promise
      },
      'PUT /api/v1/integrations/twitch/listening': () =>
        json(200, twitchItem({ listening: false, status: 'paused', version: 2 })),
    })
    const store = useIntegrationsStore()
    await store.load()
    const stale = store.load() // started before the switch
    await store.setListening(false)
    slow.resolve(json(200, { items: [twitchItem({ listening: true, version: 1 })] }))
    await stale
    expect(store.twitch).toMatchObject({ listening: false, status: 'paused', version: 2 })
  })

  it('a rewards GET answering after a save does not overwrite the saved rows (review L2)', async () => {
    const slow = deferred<Response>()
    mockApi({
      'GET /api/v1/integrations/twitch/rewards': () => slow.promise,
      'PUT /api/v1/integrations/twitch/rewards': () => json(200, rewardSet({ version: 2 })),
    })
    const store = useIntegrationsStore()
    const stale = store.loadRewards()
    await store.saveRewards({ ...rewardSet(), rewards: [{ cost: 100, color: '#9147FF' }] })
    const pending = rewardSet({ version: 1 })
    pending.rewards = pending.rewards.map((r) => ({ ...r, state: 'pending' }))
    slow.resolve(json(200, pending))
    await stale
    expect(store.rewards?.version).toBe(2)
    expect(store.rewards?.rewards.every((r) => r.state === 'ok')).toBe(true)
  })

  it('reset() forgets everything (logout)', async () => {
    mockApi({ 'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }) })
    const store = useIntegrationsStore()
    await store.load()
    store.reset()
    expect(store.status).toBe('idle')
    expect(store.connected).toBe(false)
    expect(store.rewards).toBeNull()
  })

  it('reset() drops refetches waiting out the throttle (review M16, follow-up 3)', async () => {
    vi.useFakeTimers()
    try {
      reloadThrottle.ms = 500
      const { requests } = mockApi({
        'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }),
        'GET /api/v1/integrations/twitch/rewards': () => json(200, rewardSet()),
      })
      const store = useIntegrationsStore()
      await store.load()
      store.watchRewards()
      await store.loadRewards()
      emitIntegrations(2) // both refetches wait out the throttle
      store.reset() // logout
      await vi.advanceTimersByTimeAsync(1000)
      expect(requests.filter((r) => r.method === 'GET')).toHaveLength(2)
      expect(store.status).toBe('idle')
      expect(store.connected).toBe(false)
      expect(store.rewards).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it('switches listening with the server answer', async () => {
    const { requests } = mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }),
      'PUT /api/v1/integrations/twitch/listening': () =>
        json(200, twitchItem({ listening: false, status: 'paused', version: 2 })),
    })
    const store = useIntegrationsStore()
    await store.load()
    await store.setListening(false)
    expect(requests[1]?.body).toEqual({ listening: false })
    expect(store.twitch).toMatchObject({ listening: false, status: 'paused' })
  })

  it('disconnect refused with unsettled_redemptions keeps the count; force goes through', async () => {
    let connected = true
    const { requests } = mockApi({
      'GET /api/v1/integrations': () =>
        json(200, { items: [connected ? twitchItem() : { ...twitchItem(), connected: false }] }),
      'DELETE /api/v1/integrations/twitch': () =>
        json(409, { code: 'unsettled_redemptions', message: 'x', count: 3 }),
      'DELETE /api/v1/integrations/twitch?force=true': () => {
        connected = false
        return noContent()
      },
    })
    const store = useIntegrationsStore()
    await store.load()
    const refused = await store.disconnect().catch((error: unknown) => error)
    expect(isApiError(refused, 'unsettled_redemptions') && refused.count).toBe(3)
    await store.disconnect(true)
    expect(store.connected).toBe(false)
    expect(requests.map((r) => `${r.method} ${r.url}`)).toEqual([
      'GET /api/v1/integrations',
      'DELETE /api/v1/integrations/twitch',
      'DELETE /api/v1/integrations/twitch?force=true',
      'GET /api/v1/integrations',
    ])
  })

  it('after a disconnect the connection is gone even if the refetch fails (review L28)', async () => {
    let gets = 0
    mockApi({
      'GET /api/v1/integrations': () =>
        ++gets === 1 ? json(200, { items: [twitchItem({ unsettled: 2 })] }) : json(503, {}),
      'GET /api/v1/integrations/twitch/rewards': () => json(200, rewardSet()),
      'DELETE /api/v1/integrations/twitch?force=true': () => noContent(),
    })
    const store = useIntegrationsStore()
    await store.load()
    await store.loadRewards()
    await store.disconnect(true)
    expect(store.connected).toBe(false)
    expect(store.unsettled).toBe(0)
    expect(store.status).toBe('ready')
    expect(store.rewards).toBeNull()
    expect(store.rewardsStatus).toBe('idle')
  })

  it('builds the connect URL for a top-level navigation', () => {
    expect(twitchConnectUrl('/settings#twitch')).toBe(
      '/api/v1/integrations/twitch/connect?returnTo=%2Fsettings%23twitch',
    )
  })
})

describe('integration status wording (m3-design §5.3)', () => {
  const t = (key: string, named?: Record<string, unknown>) =>
    named ? `${key}:${JSON.stringify(named)}` : key

  it('maps each status to a pill', () => {
    expect(statusOf(undefined)).toBe('notConnected')
    expect(statusOf(twitchItem({ connected: false }))).toBe('notConnected')
    expect(pillOf(twitchItem())).toBe('active')
    expect(pillOf(twitchItem({ status: 'paused' }))).toBe('info')
    expect(pillOf(twitchItem({ status: 'reconnecting' }))).toBe('reconnecting')
    expect(pillOf(twitchItem({ status: 'error' }))).toBe('error')
    expect(pillOf(twitchItem({ status: 'needs_reauth' }))).toBe('error')
    expect(statusOf(twitchItem({ status: 'something_new' }))).toBe('error')
  })

  it('never shows a raw code: unknown codes get the generic text', () => {
    expect(twitchErrorText('not_affiliate', t)).toContain('twitchErrors.not_affiliate')
    expect(twitchErrorText('Bad Request: <html>', t)).toContain('twitchErrors.unknown')
    expect(twitchErrorText(undefined, t)).toContain('twitchErrors.unknown')
  })
})
