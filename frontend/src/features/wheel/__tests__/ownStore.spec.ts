import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises } from '@vue/test-utils'
import type { OwnWheel, Spin } from '@/shared/api/contract'
import { emitWheelMessage } from '@/shared/api/ws'
import { json, lastOf, mockFetch, type RecordedRequest } from '@/__tests__/fetchMock'
import { retry } from '@/features/auction/commands'
import { spin as buildSpin } from '@/features/auction/__fixtures__/builders'
import { saveDelay, useOwnWheelStore } from '../store'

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
function server(initial: OwnWheel = { version: 3, items, spin: null }) {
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
    await store.flush()
    await flushPromises()
    expect(store.notice?.kind).toBe('conflict')
    expect(store.version).toBe(7)
    expect(store.items).toEqual([{ name: 'Elsewhere', amount: 2 }])
    expect(store.dirty).toBe(false)
  })

  it('recreates an expired list (409 with seq 0) from the local edits', async () => {
    const { state } = server()
    const store = useOwnWheelStore()
    await store.load()
    state.version = 0 // expired on the server
    store.setItems([{ name: 'Kept', amount: 1 }])
    await store.flush()
    await flushPromises()
    expect(store.notice).toBeNull()
    expect(store.version).toBe(1)
    expect(state.items).toEqual([{ name: 'Kept', amount: 1 }])
  })

  it('spins with a client spin id, retried with the same id', async () => {
    const { handlers, api } = server()
    const sleep = vi.spyOn(retry, 'sleep').mockResolvedValue()
    let calls = 0
    const drawn = ownSpin('s-1')
    handlers['POST /api/v1/wheel/spin'] = () => {
      calls += 1
      return calls === 1 ? json(503, { code: 'unavailable', message: '' }) : json(200, drawn)
    }
    const store = useOwnWheelStore()
    await store.load()
    const result = await store.spinList()
    expect(result).toEqual(drawn)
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
    handlers['POST /api/v1/wheel/spin'] = () => json(200, ownSpin('s-2'))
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
    handlers['POST /api/v1/wheel/spin'] = () => json(200, ownSpin('s-3'))
    const store = useOwnWheelStore()
    await store.load()
    await store.spinList()
    expect(store.spinCurrent).toBe(true)
    store.setItems([{ name: 'Changed', amount: 1 }])
    expect(store.spinCurrent).toBe(false)
  })
})
