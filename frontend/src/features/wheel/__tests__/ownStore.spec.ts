import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises } from '@vue/test-utils'
import type { OwnWheel, Spin } from '@/shared/api/contract'
import { emitRealtimeOpen, emitWheelMessage } from '@/shared/api/ws'
import { deferred, json, lastOf, mockFetch, type RecordedRequest } from '@/__tests__/fetchMock'
import { retry } from '@/features/auction/commands'
import { spin as buildSpin } from '@/features/auction/__fixtures__/builders'
import { gameSim } from '../__fixtures__/gameSim'
import { OwnWheelSaveError, saveDelay, useOwnWheelStore } from '../store'

const items = [
  { name: 'Alice', amount: 5 },
  { name: 'Bob', amount: 1 },
]

function ownSpin(id: string, overrides: Partial<Spin> = {}): Spin {
  return {
    ...buildSpin(
      items.map((item, i) => ({ id: '', name: item.name, effective: item.amount, number: i + 1 })),
      2,
    ),
    id,
    seq: undefined,
    ...overrides,
  }
}

/** A tiny in-memory server for /api/v1/wheel. */
function server(initial: OwnWheel = { version: 3, items, spin: null, game: null }) {
  const state = { ...initial }
  const handlers: Partial<Record<string, (r: RecordedRequest) => Response>> = {}
  const api = mockFetch((request) => {
    const key = `${request.method} ${request.url}`
    const custom = handlers[key]
    if (custom) return custom(request)
    if (key === 'GET /api/v1/wheel') return json(200, state)
    if (key === 'PUT /api/v1/wheel') {
      const body = request.body as { version: number; items: OwnWheel['items'] }
      if (body.version !== state.version)
        return json(409, { code: 'conflict', message: '', seq: state.version })
      state.version += 1
      state.items = body.items
      return json(200, state)
    }
    return json(404, { code: 'not_found', message: '' })
  })
  return { state, api, handlers }
}

beforeEach(() => {
  setActivePinia(createPinia())
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('useOwnWheelStore', () => {
  it('loads the list and saves edits after a pause, with the version', async () => {
    const { state, api } = server()
    const store = useOwnWheelStore()
    await store.load()
    expect(store.version).toBe(3)
    expect(store.items).toEqual(items)

    store.setItems([...items, { name: 'Carol', amount: 10 }])
    store.setItems([...items, { name: 'Carol', amount: 11 }])
    expect(store.dirty).toBe(true)
    vi.advanceTimersByTime(saveDelay.ms - 1)
    expect(api.requests.filter((r) => r.method === 'PUT')).toHaveLength(0)
    vi.advanceTimersByTime(1)
    await flushPromises()
    const puts = api.requests.filter((r) => r.method === 'PUT')
    expect(puts).toHaveLength(1)
    expect(puts[0]?.body).toEqual({ version: 3, items: [...items, { name: 'Carol', amount: 11 }] })
    expect(store.version).toBe(4)
    expect(store.dirty).toBe(false)
    expect(state.items).toHaveLength(3)
  })

  it('reloads the server list after a conflict and says so', async () => {
    const { state } = server()
    const store = useOwnWheelStore()
    await store.load()
    state.version = 7
    state.items = [{ name: 'Elsewhere', amount: 2 }]
    store.setItems([])
    await expect(store.flush()).rejects.toThrow(OwnWheelSaveError)
    await flushPromises()
    expect(store.notice?.kind).toBe('conflict')
    expect(store.version).toBe(7)
    expect(store.items).toEqual([{ name: 'Elsewhere', amount: 2 }])
    expect(store.dirty).toBe(false)
  })

  it('creating over an empty (expired) list retries with its real version', async () => {
    // The server keeps an expired list's version: GET answers it with no items.
    const { state, api } = server({ version: 0, items: [], spin: null, game: null })
    const store = useOwnWheelStore()
    await store.load()
    state.version = 5 // expired elsewhere meanwhile, items stay []
    store.setItems([{ name: 'Kept', amount: 1 }])
    await store.flush()
    await flushPromises()
    expect(store.notice).toBeNull()
    expect(store.version).toBe(6)
    expect(state.items).toEqual([{ name: 'Kept', amount: 1 }])
    const puts = api.requests.filter((r) => r.method === 'PUT').map((r) => r.body)
    expect(puts).toEqual([
      { version: 0, items: [{ name: 'Kept', amount: 1 }] },
      { version: 5, items: [{ name: 'Kept', amount: 1 }] },
    ])
  })

  it('creating while another tab made a list first is a conflict', async () => {
    const { state } = server({ version: 0, items: [], spin: null, game: null })
    const store = useOwnWheelStore()
    await store.load()
    state.version = 1
    state.items = [{ name: 'Theirs', amount: 2 }]
    store.setItems([{ name: 'Mine', amount: 1 }])
    await expect(store.flush()).rejects.toThrow(OwnWheelSaveError)
    await flushPromises()
    expect(store.notice?.kind).toBe('conflict')
    expect(store.items).toEqual([{ name: 'Theirs', amount: 2 }])
  })

  it('refuses to send a list larger than 1 MiB, once, with a notice', async () => {
    const { api } = server()
    const store = useOwnWheelStore()
    await store.load()
    const long = '€'.repeat(200) // 3 bytes each in UTF-8: ~1.2 MB in all
    store.setItems(Array.from({ length: 2000 }, () => ({ name: long, amount: 1 })))
    await expect(store.flush()).rejects.toThrow(OwnWheelSaveError)
    expect(store.notice?.kind).toBe('tooBig')
    expect(api.requests.filter((r) => r.method === 'PUT')).toHaveLength(0)
    await expect(store.spinList()).rejects.toThrow(OwnWheelSaveError)
    expect(api.requests.filter((r) => r.method === 'POST')).toHaveLength(0)
  })

  it('keeps item identity across a save and a reload (rows are keyed by it)', async () => {
    server()
    const store = useOwnWheelStore()
    await store.load()
    const edited = [...store.items, { name: 'Carol', amount: 3 }]
    store.setItems(edited)
    await store.flush()
    expect(store.items).toBe(edited)
    await store.load()
    expect(store.items[2]).toBe(edited[2])
  })

  it('spins with a client spin id, retried with the same id', async () => {
    const { handlers, api } = server()
    const sleep = vi.spyOn(retry, 'sleep').mockResolvedValue()
    let calls = 0
    const drawn = ownSpin('s-1')
    handlers['POST /api/v1/wheel/spin'] = () => {
      calls += 1
      return calls === 1
        ? json(503, { code: 'unavailable', message: '' })
        : json(200, { spin: drawn, game: null })
    }
    const store = useOwnWheelStore()
    await store.load()
    const result = await store.spinList()
    expect(result?.spin).toMatchObject({ id: 's-1' })
    const posts = api.requests.filter((r) => r.method === 'POST')
    expect(posts).toHaveLength(2)
    const ids = posts.map((r) => (r.body as { clientSpinId: string }).clientSpinId)
    expect(ids[0]).toMatch(/^[A-Za-z0-9_-]{1,64}$/)
    expect(ids[1]).toBe(ids[0])
    expect(posts[0]?.body).toMatchObject({ version: 3 })
    expect(store.spin).toEqual(drawn)
    expect(store.spinCurrent).toBe(true)
    sleep.mockRestore()
  })

  it('saves pending edits before spinning', async () => {
    const { handlers, api } = server()
    handlers['POST /api/v1/wheel/spin'] = () => json(200, { spin: ownSpin('s-2'), game: null })
    const store = useOwnWheelStore()
    await store.load()
    store.setItems([{ name: 'Only', amount: 1 }])
    await store.spinList()
    const methods = api.requests.map((r) => r.method)
    expect(methods.indexOf('PUT')).toBeLessThan(methods.indexOf('POST'))
    expect(lastOf(api.requests)?.body).toMatchObject({ version: 4 })
  })

  it('plays spins from other tabs, ignores repeats and refetches newer versions', async () => {
    const { state, api } = server()
    const store = useOwnWheelStore()
    const release = store.activate()
    await store.load()
    const other = ownSpin('s-9')
    emitWheelMessage({ version: 3, spin: other })
    expect(store.spin).toBe(other)
    emitWheelMessage({ version: 3, spin: { ...other } }) // a retried spin re-published
    expect(store.spin).toBe(other)
    const gets = () => api.requests.filter((r) => r.method === 'GET').length
    const before = gets()
    state.version = 4
    emitWheelMessage({ version: 4 })
    await flushPromises()
    expect(gets()).toBe(before + 1)
    expect(store.version).toBe(4)
    release()
  })

  it('marks the spin not current after an edit', async () => {
    const { handlers } = server()
    handlers['POST /api/v1/wheel/spin'] = () => json(200, { spin: ownSpin('s-3'), game: null })
    const store = useOwnWheelStore()
    await store.load()
    await store.spinList()
    expect(store.spinCurrent).toBe(true)
    store.setItems([{ name: 'Changed', amount: 1 }])
    expect(store.spinCurrent).toBe(false)
  })

  describe('M3 review', () => {
    const posts = (api: { requests: RecordedRequest[] }) =>
      api.requests.filter((r) => r.method === 'POST')

    it('H6: a spin waiting for a save that lost a race stops after the reload', async () => {
      const { state, api, handlers } = server()
      handlers['POST /api/v1/wheel/spin'] = () => json(200, { spin: ownSpin('s-x'), game: null })
      const store = useOwnWheelStore()
      await store.load()
      state.version = 7
      state.items = [{ name: 'Elsewhere', amount: 2 }]
      store.setItems([{ name: 'Mine', amount: 1 }])
      await expect(store.spinList()).rejects.toThrow(OwnWheelSaveError)
      expect(store.notice?.kind).toBe('conflict')
      expect(store.items).toEqual([{ name: 'Elsewhere', amount: 2 }])
      expect(posts(api)).toHaveLength(0)
      expect(store.spin).toBeNull()
    })

    it('H7: a reload during unsaved edits keeps their version, so the save gets its 409', async () => {
      const { state, api } = server()
      const store = useOwnWheelStore()
      await store.load()
      store.setItems([{ name: 'Mine', amount: 1 }])
      state.version = 7 // another tab saved
      state.items = [{ name: 'Theirs', amount: 2 }]
      await store.load()
      expect(store.version).toBe(3)
      expect(store.items).toEqual([{ name: 'Mine', amount: 1 }]) // the edits stay on screen
      await expect(store.flush()).rejects.toThrow(OwnWheelSaveError)
      expect(api.requests.filter((r) => r.method === 'PUT').map((r) => r.body)).toEqual([
        { version: 3, items: [{ name: 'Mine', amount: 1 }] },
      ])
      expect(state.items).toEqual([{ name: 'Theirs', amount: 2 }]) // not overwritten
      expect(store.items).toEqual([{ name: 'Theirs', amount: 2 }])
      expect(store.notice?.kind).toBe('conflict')
    })

    it("H7: edits on a new list take an empty server list's version without a 409", async () => {
      // An expired list keeps its version.
      const { state, api } = server({ version: 5, items: [], spin: null, game: null })
      const store = useOwnWheelStore()
      const loading = store.load()
      store.setItems([{ name: 'Mine', amount: 1 }]) // edited while the first load was out
      await loading
      expect(store.version).toBe(5)
      await store.flush()
      expect(api.requests.filter((r) => r.method === 'PUT').map((r) => r.body)).toEqual([
        { version: 5, items: [{ name: 'Mine', amount: 1 }] },
      ])
      expect(state.items).toEqual([{ name: 'Mine', amount: 1 }])
    })

    it('M20: reloading an expired list forgets its spin', async () => {
      const { state, handlers } = server()
      handlers['POST /api/v1/wheel/spin'] = () => json(200, { spin: ownSpin('s-4'), game: null })
      const store = useOwnWheelStore()
      await store.load()
      await store.spinList()
      expect(store.spinCurrent).toBe(true)
      state.items = [] // expired: items and spin wiped, version kept
      state.spin = null
      await store.load()
      expect(store.spin).toBeNull()
      expect(store.spinCurrent).toBe(false)
    })

    it('M20: a reload sent before a spin does not take the spin back', async () => {
      const { handlers } = server()
      handlers['POST /api/v1/wheel/spin'] = () => json(200, { spin: ownSpin('s-5'), game: null })
      const store = useOwnWheelStore()
      await store.load()
      const answer = deferred<Response>()
      handlers['GET /api/v1/wheel'] = () => answer.promise as unknown as Response
      const loading = store.load()
      await store.spinList()
      answer.resolve(json(200, { version: 3, items, spin: null, game: null }))
      await loading
      expect(store.spin?.id).toBe('s-5')
      expect(store.spinCurrent).toBe(true)
    })

    it('L23: a reconnect retries a load that failed', async () => {
      const { handlers, api } = server()
      handlers['GET /api/v1/wheel'] = () => json(503, { code: 'unavailable', message: '' })
      const store = useOwnWheelStore()
      const release = store.activate()
      await expect(store.load()).rejects.toMatchObject({ code: 'unavailable' })
      expect(store.phase).toBe('error')
      delete handlers['GET /api/v1/wheel']
      emitRealtimeOpen()
      await flushPromises()
      expect(store.phase).toBe('ready')
      expect(api.requests.filter((r) => r.method === 'GET')).toHaveLength(2)
      release()
    })

    it('L23: a disposed store does not save its pending edits later', async () => {
      const { api } = server()
      const store = useOwnWheelStore()
      await store.load()
      store.setItems([{ name: 'Late', amount: 1 }])
      store.$dispose()
      vi.advanceTimersByTime(saveDelay.ms * 2)
      await flushPromises()
      expect(api.requests.filter((r) => r.method === 'PUT')).toHaveLength(0)
    })
  })
})

describe('games on the own list (M7)', () => {
  const slots = [
    { key: '1', name: 'Alice', weight: 5 },
    { key: '2', name: 'Bob', weight: 1 },
    { key: '3', name: 'Cid', weight: 3 },
  ]

  it('starts a game, then names it for every round', async () => {
    const { api, handlers } = server()
    const sim = gameSim({ format: 'dropout', slots })
    const keys = ['2', '3']
    handlers['POST /api/v1/wheel/spin'] = () => json(200, sim.play(keys.shift()!))
    const store = useOwnWheelStore()
    await store.load()
    await store.spinList({ start: { format: 'dropout', group: 2, show: 10 } })
    expect(store.game?.round).toBe(1)
    await store.spinList({ game: 'g-1' })
    expect(store.game?.left.map((s) => s.name)).toEqual(['Alice'])
    const bodies = api.requests.filter((r) => r.method === 'POST').map((r) => r.body)
    expect(bodies[0]).toMatchObject({ start: { format: 'dropout', group: 2, show: 10 } })
    expect(bodies[1]).toMatchObject({ game: 'g-1' })
    expect(bodies[1]).not.toHaveProperty('start')
  })

  it('a late answer never takes a round back; no game in a message ends it', async () => {
    server()
    const store = useOwnWheelStore()
    store.activate()
    await store.load()
    const sim = gameSim({ format: 'dropout', slots })
    const first = sim.play('2')
    const second = sim.play('3')
    emitWheelMessage({ version: 3, ...second })
    emitWheelMessage({ version: 3, ...first })
    expect(store.game?.round).toBe(2)
    expect(store.spin?.id).toBe('g-1-r2')
    emitWheelMessage({ version: 3 })
    expect(store.game).toBeNull()
  })

  it('gives the game up', async () => {
    const { handlers, state } = server()
    const store = useOwnWheelStore()
    await store.load()
    emitWheelMessage({ version: 3 })
    handlers['POST /api/v1/wheel/spin'] = () =>
      json(200, gameSim({ format: 'battle', slots }).play('2'))
    await store.spinList({ start: { format: 'battle', group: 2, show: 10 } })
    expect(store.game).not.toBeNull()
    handlers['DELETE /api/v1/wheel/game'] = () => json(200, { ...state, game: null })
    await store.cancelGame()
    expect(store.game).toBeNull()
  })

  it('tells why a game is gone: a list saved elsewhere, not a game given up', async () => {
    const { state } = server()
    const store = useOwnWheelStore()
    store.activate()
    await store.load()
    emitWheelMessage({ version: 3, ...gameSim({ format: 'dropout', slots }).play('2') })
    emitWheelMessage({ version: 3 })
    expect(store.notice).toBeNull()

    emitWheelMessage({ version: 3, ...gameSim({ format: 'dropout', slots, id: 'g-2' }).play('2') })
    state.version = 4
    emitWheelMessage({ version: 4 })
    expect(store.notice?.kind).toBe('gameEnded')
  })

  it('tells it also when the socket was away while the list was saved', async () => {
    const { state } = server()
    const store = useOwnWheelStore()
    store.activate()
    await store.load()
    emitWheelMessage({ version: 3, ...gameSim({ format: 'dropout', slots }).play('2') })
    state.version = 4
    state.spin = store.spin && { ...store.spin, current: false }
    emitRealtimeOpen()
    await flushPromises()
    expect(store.game).toBeNull()
    expect(store.notice?.kind).toBe('gameEnded')
  })
})
