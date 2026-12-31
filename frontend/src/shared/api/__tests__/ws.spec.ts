import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest'
import {
  backoffDelay,
  createRealtimeClient,
  emitAccess,
  emitAuctionAnnouncement,
  emitModeratedChange,
  emitModeratorsChanged,
  emitTeam,
  onAccess,
  onAuctionAnnounced,
  onModeratedChange,
  onModeratorsChanged,
  onTeam,
  realtimeUserId,
  setRealtimeUserId,
  type AccessMessage,
  type AuctionAnnouncement,
  type LiveServerMessage,
  type ModeratedChange,
  type ModeratorsMessage,
  type TeamMessage,
  type RealtimeError,
  type RealtimeClientOptions,
  type WebSocketLike,
} from '../ws'
import type { ClientMessage } from '../generated/realtime'
import type { AuctionState, LiveEvent } from '../contract'
import { deferred, json, lastOf, mockFetch } from '@/__tests__/fetchMock'

class FakeSocket implements WebSocketLike {
  onopen: ((event: Event) => void) | null = null
  onmessage: ((event: MessageEvent) => void) | null = null
  onclose: ((event: CloseEvent) => void) | null = null
  onerror: ((event: Event) => void) | null = null
  readonly sent: ClientMessage[] = []
  closedWith: { code?: number; reason?: string } | undefined

  constructor(readonly url: string) {}

  send(data: string): void {
    this.sent.push(JSON.parse(data) as ClientMessage)
  }

  close(code?: number, reason?: string): void {
    this.closedWith = { code, reason }
  }

  // ── server side ──
  open(): void {
    this.onopen?.(new Event('open'))
  }

  receive(message: LiveServerMessage): void {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(message) }))
  }

  receiveRaw(data: string): void {
    this.onmessage?.(new MessageEvent('message', { data }))
  }

  serverClose(code: number, reason = ''): void {
    this.onclose?.({ code, reason } as CloseEvent)
  }

  /** The upgrade never succeeded (network error or a 401 the browser cannot see). */
  fail(): void {
    this.onerror?.(new Event('error'))
    this.serverClose(1006)
  }
}

function setup(options: Partial<RealtimeClientOptions> = {}) {
  const sockets: FakeSocket[] = []
  const checkSession = vi.fn<() => Promise<boolean>>(async () => true)
  const onUnauthorized = vi.fn<() => void>()
  const onForbidden = vi.fn<() => void>()
  const onError = vi.fn<(error: RealtimeError) => void>()
  const onSettingsChanged = vi.fn<(version: number) => void>()
  const reportError = vi.fn<(error: unknown) => void>()
  const client = createRealtimeClient({
    url: 'ws://app.test/ws',
    createSocket: (url) => {
      const socket = new FakeSocket(url)
      sockets.push(socket)
      return socket
    },
    random: () => 0.5,
    checkSession,
    onUnauthorized,
    onForbidden,
    onError,
    onSettingsChanged,
    reportError,
    ...options,
  })
  const last = () => {
    const socket = lastOf(sockets)
    if (!socket) throw new Error('no socket yet')
    return socket
  }
  return {
    client,
    sockets,
    last,
    checkSession,
    onUnauthorized,
    onForbidden,
    onError,
    onSettingsChanged,
    reportError,
  }
}

interface MockSubscriber {
  onSnapshot: Mock<(state: AuctionState, seq: number) => void>
  onEvents: Mock<(events: LiveEvent[]) => void>
  onError: Mock<(error: RealtimeError) => void>
  onForbidden: Mock<() => void>
}

function subscriber(overrides: Partial<MockSubscriber> = {}): MockSubscriber {
  return {
    onSnapshot: vi.fn<MockSubscriber['onSnapshot']>(),
    onEvents: vi.fn<MockSubscriber['onEvents']>(),
    onError: vi.fn<(error: RealtimeError) => void>(),
    onForbidden: vi.fn<() => void>(),
    ...overrides,
  }
}

/** Every delivered event seq, in order. */
const seqs = (sub: MockSubscriber) =>
  sub.onEvents.mock.calls.flatMap(([events]) => events.map((e) => e.seq))

const liveEvent = (seq: number): LiveEvent => ({
  seq,
  type: 'Test',
  at: '2026-11-21T12:00:00Z',
  actor: { kind: 'system' },
  ops: [],
})

const events = (auctionId: string, ...seqList: number[]): LiveServerMessage => ({
  type: 'events',
  auctionId,
  events: seqList.map(liveEvent),
})

const state = (seq: number): AuctionState => ({
  seq,
  auction: {
    id: 'a1',
    name: 'Test',
    type: 'games',
    typeLabel: '',
    status: 'live',
    createdAt: '2026-11-21T12:00:00Z',
  },
  timer: { state: 'stopped', remainingMs: 600000, runMs: 0 },
  lots: [],
  pending: [],
  spin: null,
  game: null,
  seal: null,
  wheelOut: [],
  limits: { maxBids: 10000, maxLots: 2000 },
})

const snapshot = (auctionId: string, seq: number): LiveServerMessage => ({
  type: 'snapshot',
  auctionId,
  seq,
  state: state(seq),
})

const subscribes = (socket: FakeSocket) =>
  socket.sent.filter((message) => message.type === 'subscribe')

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-11-21T12:00:00Z'))
})

afterEach(() => {
  vi.useRealTimers()
})

describe('backoffDelay', () => {
  it('stays within [0, min(30 s, 0.5 s · 2^attempt))', () => {
    const caps = [500, 1000, 2000, 4000, 8000, 16000, 30000, 30000, 30000]
    caps.forEach((cap, attempt) => {
      expect(backoffDelay(attempt, () => 0)).toBe(0)
      const high = backoffDelay(attempt, () => 0.999999)
      expect(high).toBeLessThan(cap)
      expect(high).toBeGreaterThanOrEqual(cap - 1)
      expect(backoffDelay(attempt, () => 0.5)).toBe(cap / 2)
    })
    expect(backoffDelay(1000, () => 0.999999)).toBeLessThan(30000)
  })
})

describe('realtime client', () => {
  it('connects lazily on the first subscription and subscribes once open', () => {
    const { client, sockets, last } = setup()
    expect(sockets).toHaveLength(0)
    expect(client.status.value).toBe('idle')

    client.subscribe('a1', subscriber())
    client.subscribe('a2', subscriber(), { afterSeq: 7 })
    expect(sockets).toHaveLength(1)
    expect(last().url).toBe('ws://app.test/ws')
    expect(client.status.value).toBe('connecting')
    expect(last().sent).toEqual([])

    last().open()
    expect(client.status.value).toBe('open')
    expect(last().sent).toEqual([
      { type: 'subscribe', auctionId: 'a1' },
      { type: 'subscribe', auctionId: 'a2', afterSeq: 7 },
    ])

    // afterSeq 0 means "no baseline": the server sends a snapshot.
    client.subscribe('a3', subscriber(), { afterSeq: 0 })
    expect(lastOf(last().sent)).toEqual({ type: 'subscribe', auctionId: 'a3' })
    expect(sockets).toHaveLength(1)
  })

  it('derives the server clock offset from hello', () => {
    const { client, last } = setup()
    client.subscribe('a1', subscriber())
    last().open()
    expect(client.clockOffset()).toBe(0)

    last().receive({ type: 'hello', serverTime: Date.now() + 5000, heartbeatMs: 25000 })
    expect(client.clockOffset()).toBe(5000)
    expect(client.serverNow()).toBe(Date.now() + 5000)

    vi.advanceTimersByTime(1000)
    expect(client.serverNow()).toBe(Date.now() + 5000)

    last().receive({ type: 'hello', serverTime: Date.now() - 250 })
    expect(client.clockOffset()).toBe(-250)
  })

  it('takes a snapshot as the baseline, then delivers events in seq order', () => {
    const { client, last } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub)
    last().open()

    last().receive(events('a1', 1, 2)) // no baseline yet: ignored
    last().receive(snapshot('a1', 3))
    expect(sub.onSnapshot).toHaveBeenCalledTimes(1)
    expect(sub.onSnapshot.mock.calls[0]?.[1]).toBe(3)
    expect(sub.onSnapshot.mock.calls[0]?.[0].seq).toBe(3)

    last().receive(events('a1', 3, 4)) // 3 is old
    last().receive(events('a1', 4)) // duplicate
    last().receive(events('a1', 2)) // old
    last().receive(events('a1', 5, 6))
    last().receive(events('other', 7))
    expect(seqs(sub)).toEqual([4, 5, 6])
    // One call per frame with only the new events; nothing for frames without any.
    expect(sub.onEvents).toHaveBeenCalledTimes(2)
  })

  it('accepts a replay frame when subscribed with afterSeq (no snapshot needed)', () => {
    const { client, last } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub, { afterSeq: 3 })
    last().open()
    last().receive(events('a1')) // empty: confirms the subscription
    last().receive(events('a1', 4, 5))
    expect(sub.onSnapshot).not.toHaveBeenCalled()
    expect(seqs(sub)).toEqual([4, 5])
  })

  it('resyncs on a gap: delivers up to the gap, re-subscribes without afterSeq', () => {
    const { client, last } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub, { afterSeq: 1 })
    last().open()

    last().receive(events('a1', 2, 4)) // 3 is missing
    expect(seqs(sub)).toEqual([2])
    expect(last().sent.slice(-2)).toEqual([
      { type: 'unsubscribe', auctionId: 'a1' },
      { type: 'subscribe', auctionId: 'a1' },
    ])

    last().receive(events('a1', 5)) // in flight before the snapshot: ignored
    expect(seqs(sub)).toEqual([2])
    last().receive(snapshot('a1', 6))
    expect(sub.onSnapshot).toHaveBeenCalledTimes(1)
    last().receive(events('a1', 6, 7))
    expect(seqs(sub)).toEqual([2, 7])
  })

  it('a snapshot replaces the baseline at any time', () => {
    const { client, last } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub, { afterSeq: 10 })
    last().open()
    last().receive(snapshot('a1', 4)) // e.g. the server restarted from an older snapshot
    last().receive(events('a1', 5))
    expect(seqs(sub)).toEqual([5])
  })

  it('passes settings changes to onSettingsChanged', () => {
    const { client, last, onSettingsChanged } = setup()
    client.subscribe('a1', subscriber())
    last().open()
    last().receive({ type: 'settings', version: 7 })
    expect(onSettingsChanged).toHaveBeenCalledWith(7)
  })

  it('reconnects with exponential backoff and full jitter', async () => {
    const { client, sockets, last } = setup()
    client.subscribe('a1', subscriber())
    last().open()

    last().serverClose(1006)
    expect(client.status.value).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(249)
    expect(sockets).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1) // 0.5 · 500 ms
    expect(sockets).toHaveLength(2)
    expect(client.status.value).toBe('reconnecting')

    last().fail()
    await vi.advanceTimersByTimeAsync(499)
    expect(sockets).toHaveLength(2)
    await vi.advanceTimersByTimeAsync(1) // 0.5 · 1000 ms
    expect(sockets).toHaveLength(3)

    last().fail()
    await vi.advanceTimersByTimeAsync(1000) // 0.5 · 2000 ms
    expect(sockets).toHaveLength(4)

    last().open()
    expect(client.status.value).toBe('open')
  })

  it('caps the backoff at 30 s', async () => {
    const { client, sockets, last } = setup({ random: () => 0.999999 })
    client.subscribe('a1', subscriber())
    for (let attempt = 0; attempt < 12; attempt++) {
      const before = sockets.length
      last().fail()
      await vi.advanceTimersByTimeAsync(30_000)
      expect(sockets).toHaveLength(before + 1)
    }
  })

  it('resets the backoff after a stable connection', async () => {
    const { client, sockets, last } = setup()
    client.subscribe('a1', subscriber())
    for (let i = 0; i < 4; i++) {
      last().fail()
      await vi.advanceTimersByTimeAsync(30_000)
    }
    last().open()
    await vi.advanceTimersByTimeAsync(10_000)
    const before = sockets.length
    last().serverClose(1006)
    await vi.advanceTimersByTimeAsync(250)
    expect(sockets).toHaveLength(before + 1)
  })

  it('does not reset the backoff after a short-lived connection', async () => {
    const { client, sockets, last } = setup()
    client.subscribe('a1', subscriber())
    last().fail()
    await vi.advanceTimersByTimeAsync(250)
    last().fail()
    await vi.advanceTimersByTimeAsync(500)
    last().open()
    await vi.advanceTimersByTimeAsync(1000)
    const before = sockets.length
    last().serverClose(1006)
    await vi.advanceTimersByTimeAsync(999)
    expect(sockets).toHaveLength(before)
    await vi.advanceTimersByTimeAsync(1)
    expect(sockets).toHaveLength(before + 1)
  })

  it('resumes every subscription with afterSeq = last seq seen after a reconnect', async () => {
    const { client, last } = setup()
    client.subscribe('a1', subscriber(), { afterSeq: 3 })
    client.subscribe('a2', subscriber())
    last().open()
    last().receive(events('a1', 4, 5))
    last().receive(snapshot('a2', 20))

    last().serverClose(1006)
    await vi.advanceTimersByTimeAsync(250)
    last().open()
    expect(subscribes(last())).toEqual([
      { type: 'subscribe', auctionId: 'a1', afterSeq: 5 },
      { type: 'subscribe', auctionId: 'a2', afterSeq: 20 },
    ])
  })

  it('1012: reconnects after the hinted delay and resumes', async () => {
    const { client, sockets, last } = setup()
    client.subscribe('a1', subscriber(), { afterSeq: 1 })
    last().open()
    last().receive(events('a1', 2))

    last().serverClose(1012, JSON.stringify({ reconnectInMs: 2000 }))
    expect(client.status.value).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(1999)
    expect(sockets).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(sockets).toHaveLength(2)
    last().open()
    expect(subscribes(last())).toEqual([{ type: 'subscribe', auctionId: 'a1', afterSeq: 2 }])
  })

  it('1012 without a readable reason falls back to backoff', async () => {
    const { client, sockets, last } = setup()
    client.subscribe('a1', subscriber())
    last().open()
    last().serverClose(1012, 'going away')
    await vi.advanceTimersByTimeAsync(250)
    expect(sockets).toHaveLength(2)
  })

  it('4008: reconnects and resumes every auction with afterSeq', async () => {
    const { client, sockets, last } = setup()
    const a1 = subscriber()
    client.subscribe('a1', a1, { afterSeq: 10 })
    client.subscribe('a2', subscriber(), { afterSeq: 20 })
    last().open()
    last().receive(events('a1', 11))

    last().serverClose(4008, 'slow consumer')
    expect(client.status.value).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(250)
    expect(sockets).toHaveLength(2)
    last().open()
    expect(subscribes(last())).toEqual([
      { type: 'subscribe', auctionId: 'a1', afterSeq: 11 },
      { type: 'subscribe', auctionId: 'a2', afterSeq: 20 },
    ])
    last().receive(events('a1', 12))
    expect(seqs(a1)).toEqual([11, 12])
  })

  it('4401: stops reconnecting and signals re-login; reconnect() resumes', async () => {
    const { client, sockets, last, onUnauthorized } = setup()
    client.subscribe('a1', subscriber(), { afterSeq: 4 })
    last().open()

    last().serverClose(4401, 'session ended')
    expect(client.status.value).toBe('unauthorized')
    expect(onUnauthorized).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(120_000)
    expect(sockets).toHaveLength(1)

    client.subscribe('a2', subscriber())
    expect(sockets).toHaveLength(1)

    client.reconnect()
    expect(sockets).toHaveLength(2)
    expect(client.status.value).toBe('connecting')
    last().open()
    expect(subscribes(last())).toEqual([
      { type: 'subscribe', auctionId: 'a1', afterSeq: 4 },
      { type: 'subscribe', auctionId: 'a2' },
    ])
  })

  it('4403: drops the subscriptions, signals, and stops reconnecting', async () => {
    const { client, sockets, last, onForbidden } = setup()
    const a1 = subscriber()
    client.subscribe('a1', a1)
    last().open()

    last().serverClose(4403, 'revoked')
    expect(client.status.value).toBe('forbidden')
    expect(a1.onForbidden).toHaveBeenCalledTimes(1)
    expect(onForbidden).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(120_000)
    expect(sockets).toHaveLength(1)

    // A new subscription (another auction) starts over.
    client.subscribe('a1', subscriber())
    expect(sockets).toHaveLength(2)
    expect(client.status.value).toBe('connecting')
  })

  it('1008: reconnects with backoff', async () => {
    const { client, sockets, last } = setup()
    client.subscribe('a1', subscriber())
    last().open()
    last().serverClose(1008, 'too many messages')
    expect(client.status.value).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(250)
    expect(sockets).toHaveLength(2)
  })

  it('treats a failed upgrade as logged out when the session check says so', async () => {
    const { client, sockets, last, checkSession, onUnauthorized } = setup()
    checkSession.mockResolvedValueOnce(false)
    client.subscribe('a1', subscriber())
    last().fail()
    await vi.advanceTimersByTimeAsync(0)
    expect(checkSession).toHaveBeenCalledTimes(1)
    expect(client.status.value).toBe('unauthorized')
    expect(onUnauthorized).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(sockets).toHaveLength(1)
  })

  it('does not check the session when an open connection drops', async () => {
    const { client, last, checkSession } = setup()
    client.subscribe('a1', subscriber())
    last().open()
    last().serverClose(1006)
    await vi.advanceTimersByTimeAsync(250)
    expect(checkSession).not.toHaveBeenCalled()
  })

  it('reconnects at once when the browser comes back online', async () => {
    const { client, sockets, last } = setup({ random: () => 0.999999 })
    client.subscribe('a1', subscriber())
    for (let i = 0; i < 5; i++) {
      last().fail()
      await vi.advanceTimersByTimeAsync(30_000)
    }
    last().fail()
    await vi.advanceTimersByTimeAsync(0)
    const before = sockets.length
    window.dispatchEvent(new Event('online'))
    expect(sockets).toHaveLength(before + 1)
  })

  it('unsubscribes, and closes the socket a while after the last subscription goes', () => {
    const { client, last } = setup({ idleCloseMs: 5000 })
    const stopA = client.subscribe('a1', subscriber())
    const stopB = client.subscribe('a2', subscriber())
    last().open()

    stopA()
    expect(lastOf(last().sent)).toEqual({ type: 'unsubscribe', auctionId: 'a1' })
    stopA() // idempotent
    expect(last().sent.filter((message) => message.type === 'unsubscribe')).toHaveLength(1)

    stopB()
    vi.advanceTimersByTime(4999)
    expect(last().closedWith).toBeUndefined()

    // Coming back within the grace period reuses the socket.
    const stopC = client.subscribe('a3', subscriber())
    vi.advanceTimersByTime(10_000)
    expect(last().closedWith).toBeUndefined()

    stopC()
    vi.advanceTimersByTime(5000)
    expect(last().closedWith).toEqual({ code: 1000, reason: undefined })
    expect(client.status.value).toBe('idle')
  })

  it('cancels a pending reconnect when nothing is subscribed any more', async () => {
    const { client, sockets, last } = setup()
    const stop = client.subscribe('a1', subscriber())
    last().open()
    last().serverClose(1006)
    stop()
    expect(client.status.value).toBe('idle')
    await vi.advanceTimersByTimeAsync(60_000)
    expect(sockets).toHaveLength(1)
  })

  it('routes error messages to the auction, or to onError', () => {
    const { client, last, onError } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub)
    last().open()
    last().receive({ type: 'error', auctionId: 'a1', code: 'forbidden', message: 'not allowed' })
    last().receive({ type: 'error', code: 'bad_request', message: 'unknown message type' })
    expect(sub.onError).toHaveBeenCalledWith({ code: 'forbidden', message: 'not allowed' })
    expect(onError).toHaveBeenCalledWith({ code: 'bad_request', message: 'unknown message type' })
  })

  it('ignores malformed frames and unknown message types', () => {
    const { client, last } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub)
    last().open()
    last().receiveRaw('not json')
    last().receiveRaw('{"no":"type"}')
    last().receive({ type: 'future-thing', auctionId: 'a1', seq: 1 })
    last().receive({ type: 'snapshot', auctionId: 'a1', seq: 1 }) // no state
    last().receive({ type: 'events', auctionId: 'a1' }) // no events
    expect(sub.onSnapshot).not.toHaveBeenCalled()
    last().receive(snapshot('a1', 1))
    last().receive(events('a1', 2))
    expect(sub.onEvents).toHaveBeenCalledTimes(1)
  })

  it('reports subscriber exceptions without breaking delivery', () => {
    const { client, last, reportError } = setup()
    const boom = new Error('boom')
    const sub = subscriber({
      onEvents: vi.fn<(events: LiveEvent[]) => void>((list) => {
        if (list[0]?.seq === 1) throw boom
      }),
    })
    client.subscribe('a1', sub)
    last().open()
    last().receive(snapshot('a1', 0))
    last().receive(events('a1', 1))
    last().receive(events('a1', 2))
    expect(reportError).toHaveBeenCalledWith(boom)
    expect(seqs(sub)).toEqual([1, 2])
  })

  it('refuses a second subscriber for the same auction', () => {
    const { client } = setup()
    client.subscribe('a1', subscriber())
    expect(() => client.subscribe('a1', subscriber())).toThrow(/already subscribed/)
  })

  it('close() drops everything and ignores the old socket', async () => {
    const { client, sockets, last } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub)
    const socket = last()
    socket.open()
    client.close()
    expect(socket.closedWith).toEqual({ code: 1000, reason: undefined })
    expect(client.status.value).toBe('idle')
    socket.receive(snapshot('a1', 1))
    socket.serverClose(1006)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(sub.onSnapshot).not.toHaveBeenCalled()
    expect(sockets).toHaveLength(1)
  })

  // ── ported from main's M0 review fixes (H10–H12, M20) ──

  it('4401 during the idle grace period stays unauthorized', async () => {
    const { client, sockets, last } = setup({ idleCloseMs: 5000 })
    const stop = client.subscribe('a1', subscriber())
    last().open()
    stop()
    last().serverClose(4401, 'session ended')
    expect(client.status.value).toBe('unauthorized')
    await vi.advanceTimersByTimeAsync(5000)
    expect(client.status.value).toBe('unauthorized')

    // Still waiting for reconnect(), not silently idle.
    client.subscribe('a2', subscriber())
    expect(sockets).toHaveLength(1)
    expect(client.status.value).toBe('unauthorized')
    client.reconnect()
    expect(sockets).toHaveLength(2)
  })

  it('treats a failed upgrade as retryable when /me answers 503 (default session check)', async () => {
    mockFetch(() => json(503, { code: 'unavailable', message: 'db down' }, { 'Retry-After': '1' }))
    const { client, sockets, last, onUnauthorized } = setup({ checkSession: undefined })
    client.subscribe('a1', subscriber())
    last().fail()
    await vi.advanceTimersByTimeAsync(0)
    expect(client.status.value).toBe('reconnecting')
    expect(onUnauthorized).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(250)
    expect(sockets).toHaveLength(2)
    vi.unstubAllGlobals()
  })

  it('treats a failed upgrade as logged out when /me answers 401 (default session check)', async () => {
    mockFetch(() => json(401, { code: 'unauthorized', message: 'no session' }))
    const { client, last, onUnauthorized } = setup({ checkSession: undefined })
    client.subscribe('a1', subscriber())
    last().fail()
    await vi.advanceTimersByTimeAsync(0)
    expect(client.status.value).toBe('unauthorized')
    expect(onUnauthorized).toHaveBeenCalledTimes(1)
    vi.unstubAllGlobals()
  })

  it('treats a refused upgrade (e.g. 429, too many sockets) as a reconnect with backoff', async () => {
    const { client, sockets, last, onUnauthorized } = setup()
    client.subscribe('a1', subscriber())
    last().fail() // the browser sees only a failed upgrade; /me still answers 200
    await vi.advanceTimersByTimeAsync(0)
    expect(client.status.value).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(250)
    expect(sockets).toHaveLength(2)
    expect(onUnauthorized).not.toHaveBeenCalled()
  })

  it('goes idle when the last subscription goes during a session check', async () => {
    const { client, sockets, last, checkSession, onUnauthorized } = setup()
    const probe = deferred<boolean>()
    checkSession.mockReturnValueOnce(probe.promise)
    const stop = client.subscribe('a1', subscriber())
    last().fail()
    expect(client.status.value).toBe('reconnecting')
    stop()
    expect(client.status.value).toBe('idle')

    probe.resolve(false)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(client.status.value).toBe('idle')
    expect(onUnauthorized).not.toHaveBeenCalled()
    expect(sockets).toHaveLength(1)
  })

  it('ignores a stale session check once a new socket was started', async () => {
    const { client, sockets, last, checkSession, onUnauthorized } = setup()
    const probe = deferred<boolean>()
    checkSession.mockReturnValueOnce(probe.promise)
    client.subscribe('a1', subscriber())
    last().fail() // probe 1 in flight
    client.subscribe('a2', subscriber()) // connects again right away
    expect(sockets).toHaveLength(2)
    last().open()
    last().serverClose(1006) // backoff reconnect scheduled
    expect(client.status.value).toBe('reconnecting')

    probe.resolve(false) // answers for the first socket, long gone
    await vi.advanceTimersByTimeAsync(0)
    expect(onUnauthorized).not.toHaveBeenCalled()
    expect(client.status.value).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(250)
    expect(sockets).toHaveLength(3)
  })

  it('drops the socket when the browser goes offline and resumes when it is back', () => {
    const { client, sockets, last } = setup()
    client.subscribe('a1', subscriber(), { afterSeq: 3 })
    const first = last()
    first.open()
    first.receive(events('a1', 4))

    // A socket that lives through an offline spell may be half-open and never fire close.
    window.dispatchEvent(new Event('offline'))
    expect(first.closedWith).toEqual({ code: 1000, reason: undefined })
    expect(client.status.value).toBe('reconnecting')
    window.dispatchEvent(new Event('online')) // skips the backoff wait
    expect(sockets).toHaveLength(2)

    last().open()
    expect(subscribes(last())).toEqual([{ type: 'subscribe', auctionId: 'a1', afterSeq: 4 }])
    first.serverClose(1006) // the old socket's late close is ignored
    expect(client.status.value).toBe('open')
    client.close()
  })

  it('drops and resumes a held socket (no auction) on offline/online, refetching on open', () => {
    const onOpen = vi.fn<() => void>()
    const { client, sockets, last } = setup({ onOpen })
    const release = client.hold()
    const first = last()
    first.open()
    window.dispatchEvent(new Event('offline'))
    expect(first.closedWith).toEqual({ code: 1000, reason: undefined })
    expect(client.status.value).toBe('reconnecting')
    window.dispatchEvent(new Event('online'))
    expect(sockets).toHaveLength(2)
    last().open()
    expect(onOpen).toHaveBeenCalledTimes(2)
    expect(client.status.value).toBe('open')
    release()
    client.close()
  })

  it('reports a clock offset change from hello (and only a change)', () => {
    const onClockChange = vi.fn<() => void>()
    const { client, last } = setup({ onClockChange, now: () => 1_000 })
    client.hold()
    last().open()
    last().receive({ type: 'hello', serverTime: 4_000 })
    expect(client.clockOffset()).toBe(3_000)
    expect(onClockChange).toHaveBeenCalledTimes(1)
    last().receive({ type: 'hello', serverTime: 4_000 })
    expect(onClockChange).toHaveBeenCalledTimes(1)
    client.close()
  })

  it('keeps an open socket on an online event without a preceding offline', () => {
    const { client, sockets, last } = setup()
    client.subscribe('a1', subscriber())
    last().open()
    window.dispatchEvent(new Event('online'))
    expect(sockets).toHaveLength(1)
    expect(last().closedWith).toBeUndefined()
    client.close()
  })

  // ── dead-connection detection (M1 review) ──

  const liveness = {
    heartbeatMs: 1000,
    probeTimeoutMs: 500,
    checkEveryMs: 100,
    hiddenResumeMs: 10_000,
  }

  it('probes a silent socket by re-subscribing with afterSeq; an answer keeps it', async () => {
    const { client, sockets, last } = setup({ liveness })
    client.subscribe('a1', subscriber(), { afterSeq: 3 })
    last().open()
    last().receive(events('a1')) // subscription confirmed
    await vi.advanceTimersByTimeAsync(1100)
    expect(subscribes(last())).toEqual([
      { type: 'subscribe', auctionId: 'a1', afterSeq: 3 },
      { type: 'subscribe', auctionId: 'a1', afterSeq: 3 },
    ])
    last().receive(events('a1')) // the probe's answer
    await vi.advanceTimersByTimeAsync(600)
    expect(sockets).toHaveLength(1)
    expect(client.status.value).toBe('open')
  })

  it('replaces a socket whose probe goes unanswered and resumes with afterSeq', async () => {
    const { client, sockets, last } = setup({ liveness })
    client.subscribe('a1', subscriber(), { afterSeq: 3 })
    const first = last()
    first.open()
    first.receive(events('a1', 4))
    await vi.advanceTimersByTimeAsync(1100) // probe out
    await vi.advanceTimersByTimeAsync(500) // no answer
    expect(first.closedWith).toEqual({ code: 1000, reason: undefined })
    expect(client.status.value).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(250)
    expect(sockets).toHaveLength(2)
    last().open()
    expect(subscribes(last())).toEqual([{ type: 'subscribe', auctionId: 'a1', afterSeq: 4 }])
  })

  it('uses heartbeatMs from hello and never probes while frames keep arriving', async () => {
    const { client, sockets, last } = setup({ liveness })
    client.subscribe('a1', subscriber(), { afterSeq: 3 })
    last().open()
    last().receive({ type: 'hello', serverTime: Date.now(), heartbeatMs: 5000 })
    for (let seq = 4; seq < 12; seq++) {
      await vi.advanceTimersByTimeAsync(900)
      last().receive(events('a1', seq))
    }
    expect(subscribes(last())).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(4000) // < 5 s of silence since the last frame
    expect(subscribes(last())).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1200)
    expect(subscribes(last())).toHaveLength(2)
    expect(sockets).toHaveLength(1)
  })

  it('does not probe while it has no baseline (waiting for a snapshot)', async () => {
    const { client, last } = setup({ liveness })
    client.subscribe('a1', subscriber())
    last().open()
    await vi.advanceTimersByTimeAsync(5000)
    expect(subscribes(last())).toHaveLength(1)
  })

  describe('tab visibility', () => {
    let visibility: DocumentVisibilityState = 'visible'
    beforeEach(() => {
      visibility = 'visible'
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        get: () => visibility,
      })
    })
    const setVisibility = (next: DocumentVisibilityState) => {
      visibility = next
      document.dispatchEvent(new Event('visibilitychange'))
    }

    it('reconnects a held socket (own list, no auction) after a long time hidden', () => {
      const { client, sockets, last } = setup({ liveness })
      client.hold()
      const first = last()
      first.open()
      setVisibility('hidden')
      vi.setSystemTime(Date.now() + 20_000)
      setVisibility('visible')
      expect(first.closedWith).toEqual({ code: 1000, reason: undefined })
      expect(sockets).toHaveLength(2)
      client.close()
    })

    it('reconnects and resumes after a long time hidden', async () => {
      const { client, sockets, last } = setup({ liveness })
      client.subscribe('a1', subscriber(), { afterSeq: 3 })
      const first = last()
      first.open()
      first.receive(events('a1', 4))
      setVisibility('hidden')
      vi.setSystemTime(Date.now() + 20_000) // the tab slept; timers did not run
      setVisibility('visible')
      expect(first.closedWith).toEqual({ code: 1000, reason: undefined })
      expect(sockets).toHaveLength(2)
      last().open()
      expect(subscribes(last())).toEqual([{ type: 'subscribe', auctionId: 'a1', afterSeq: 4 }])
    })

    it('keeps the socket after a short time hidden', () => {
      const { client, sockets, last } = setup({ liveness })
      client.subscribe('a1', subscriber(), { afterSeq: 3 })
      last().open()
      setVisibility('hidden')
      vi.setSystemTime(Date.now() + 2_000)
      setVisibility('visible')
      expect(sockets).toHaveLength(1)
      expect(last().closedWith).toBeUndefined()
    })
  })

  it('passes auction announcements (created or ended in any tab) to onAuctionAnnounced', () => {
    const onAuctionAnnounced = vi.fn<(a: { auctionId: string; status: string }) => void>()
    const { client, last } = setup({ onAuctionAnnounced })
    client.subscribe('a1', subscriber())
    last().open()
    last().receive({ type: 'auction', auctionId: 'a2', status: 'live' })
    last().receive({ type: 'auction', auctionId: 'a2' }) // no status: ignored
    expect(onAuctionAnnounced).toHaveBeenCalledTimes(1)
    expect(onAuctionAnnounced).toHaveBeenCalledWith({ auctionId: 'a2', status: 'live' })
  })
  it('holds a connection without a subscription for user messages (M2 wheel)', () => {
    const onWheel = vi.fn<(message: { version: number; spin?: unknown }) => void>()
    const onOpen = vi.fn<() => void>()
    const { client, sockets, last } = setup({ idleCloseMs: 5000, onWheel, onOpen })
    const release = client.hold()
    expect(sockets).toHaveLength(1)
    last().open()
    expect(onOpen).toHaveBeenCalledTimes(1)
    expect(last().sent).toEqual([])

    last().receive({ type: 'wheel', version: 3 })
    expect(onWheel).toHaveBeenLastCalledWith({ version: 3 })
    const spin = { id: 's1' } as unknown as LiveServerMessage['spin']
    last().receive({ type: 'wheel', version: 3, spin })
    expect(onWheel).toHaveBeenLastCalledWith({ version: 3, spin })
    last().receive({ type: 'wheel' }) // no version: ignored
    expect(onWheel).toHaveBeenCalledTimes(2)

    // A reconnect reports the new socket open too (the own list refetches then).
    last().serverClose(1006)
    vi.advanceTimersByTime(30_000)
    expect(sockets).toHaveLength(2)
    last().open()
    expect(onOpen).toHaveBeenCalledTimes(2)

    release()
    release() // idempotent
    vi.advanceTimersByTime(4999)
    expect(last().closedWith).toBeUndefined()
    vi.advanceTimersByTime(1)
    expect(last().closedWith).toEqual({ code: 1000, reason: undefined })
    expect(client.status.value).toBe('idle')
  })

  it('keeps the socket while a hold remains after the last subscription goes', () => {
    const { client, last } = setup({ idleCloseMs: 5000 })
    const release = client.hold()
    const stop = client.subscribe('a1', subscriber())
    last().open()
    stop()
    vi.advanceTimersByTime(10_000)
    expect(last().closedWith).toBeUndefined()
    release()
    vi.advanceTimersByTime(5000)
    expect(last().closedWith).toBeDefined()
  })

  it('M3 review H5: a release after close() does not stop a later hold from connecting', () => {
    const { client, sockets, last } = setup({ idleCloseMs: 5000 })
    const releaseWheel = client.hold()
    const releaseSettings = client.hold()
    last().open()
    client.close() // logout
    releaseWheel() // the held page unmounts after the logout
    releaseSettings()
    releaseWheel()
    client.hold() // logged in again
    expect(sockets).toHaveLength(2)
    expect(client.status.value).toBe('connecting')
    last().open()
    vi.advanceTimersByTime(10_000)
    expect(last().closedWith).toBeUndefined()
    client.close()
  })

  it('M3 review L25: probes a held socket (no subscription) with a ping', async () => {
    const onError = vi.fn<(error: RealtimeError) => void>()
    const { client, sockets, last } = setup({ liveness, onError })
    client.hold()
    last().open()
    await vi.advanceTimersByTimeAsync(1100)
    expect(last().sent).toEqual([{ type: 'ping' }])
    // Today's server answers an unknown type with bad_request: proof of life, not an error.
    last().receive({ type: 'error', code: 'bad_request', message: 'unknown message type' })
    expect(onError).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(600)
    expect(sockets).toHaveLength(1)
    // Other errors still reach onError.
    last().receive({ type: 'error', code: 'bad_request', message: 'x' })
    expect(onError).toHaveBeenCalledTimes(1)
    client.close()
  })

  it('M3 review L25: replaces a held socket whose ping goes unanswered', async () => {
    const { client, sockets, last } = setup({ liveness })
    client.hold()
    const first = last()
    first.open()
    await vi.advanceTimersByTimeAsync(1100) // ping out
    await vi.advanceTimersByTimeAsync(500) // no answer
    expect(first.closedWith).toEqual({ code: 1000, reason: undefined })
    expect(client.status.value).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(250)
    expect(sockets).toHaveLength(2)
    client.close()
  })

  describe('M1 review M18: backoff and network coordination', () => {
    it('1012: a huge reconnect hint is capped at the backoff maximum', async () => {
      const { client, sockets, last } = setup()
      client.subscribe('a1', subscriber())
      last().open()
      last().serverClose(1012, JSON.stringify({ reconnectInMs: 600_000 }))
      await vi.advanceTimersByTimeAsync(29_999)
      expect(sockets).toHaveLength(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(sockets).toHaveLength(2)
    })

    it('coming back online starts the backoff over', async () => {
      const { client, sockets, last } = setup({ random: () => 0.999999 })
      client.subscribe('a1', subscriber())
      for (let i = 0; i < 5; i++) {
        last().fail()
        await vi.advanceTimersByTimeAsync(30_000)
      }
      last().fail()
      await vi.advanceTimersByTimeAsync(0)
      window.dispatchEvent(new Event('online'))
      const before = sockets.length
      last().fail() // fails again right away: the next wait is the first step's (< 0.5 s)
      await vi.advanceTimersByTimeAsync(500)
      expect(sockets).toHaveLength(before + 1)
    })

    it('a socket that was stable before going dead does not inherit an old backoff', async () => {
      const { client, sockets, last } = setup({ random: () => 0.999999 })
      client.subscribe('a1', subscriber())
      for (let i = 0; i < 5; i++) {
        last().fail()
        await vi.advanceTimersByTimeAsync(30_000)
      }
      last().open()
      await vi.advanceTimersByTimeAsync(11_000)
      last().receive(events('a1')) // keeps the watchdog quiet
      const before = sockets.length
      window.dispatchEvent(new Event('offline')) // drops the socket (dead without close)
      await vi.advanceTimersByTimeAsync(500)
      expect(sockets).toHaveLength(before + 1)
    })

    it('does not dial while the browser is offline; online connects', async () => {
      const { client, sockets, last } = setup()
      client.subscribe('a1', subscriber())
      last().open()
      const onLine = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
      window.dispatchEvent(new Event('offline'))
      await vi.advanceTimersByTimeAsync(120_000)
      expect(sockets).toHaveLength(1)
      expect(client.status.value).toBe('reconnecting')
      onLine.mockReturnValue(true)
      window.dispatchEvent(new Event('online'))
      expect(sockets).toHaveLength(2)
      onLine.mockRestore()
      client.close()
    })

    it('online does not wait for a session check that hangs', async () => {
      const { client, sockets, last, checkSession } = setup()
      checkSession.mockReturnValue(new Promise<boolean>(() => {}))
      client.subscribe('a1', subscriber())
      last().fail() // session check out, never answers
      await vi.advanceTimersByTimeAsync(60_000)
      expect(sockets).toHaveLength(1)
      window.dispatchEvent(new Event('online'))
      expect(sockets).toHaveLength(2)
      client.close()
    })

    it('the default session check gives up after a while and reconnects', async () => {
      vi.stubGlobal(
        'fetch',
        vi.fn(
          (_input: unknown, init: RequestInit = {}) =>
            new Promise((_resolve, reject) => {
              init.signal?.addEventListener('abort', () => reject(init.signal?.reason))
            }),
        ),
      )
      const { client, sockets, last } = setup({ checkSession: undefined })
      client.subscribe('a1', subscriber())
      last().fail()
      await vi.advanceTimersByTimeAsync(9_000)
      expect(sockets).toHaveLength(1)
      await vi.advanceTimersByTimeAsync(1_000 + 500)
      expect(sockets).toHaveLength(2)
      expect(client.status.value).toBe('reconnecting')
      client.close()
      vi.unstubAllGlobals()
    })
  })

  describe('M1 review L29', () => {
    it('resyncs a subscription at most once a second', async () => {
      const { client, last } = setup()
      client.subscribe('a1', subscriber(), { afterSeq: 1 })
      last().open()
      last().receive(events('a1', 3)) // gap → resync now
      last().receive(snapshot('a1', 3))
      last().receive(events('a1', 5)) // gap again within 1 s → held back
      expect(subscribes(last())).toHaveLength(2)
      await vi.advanceTimersByTimeAsync(1000)
      expect(subscribes(last())).toHaveLength(3)
      expect(lastOf(subscribes(last()))).toEqual({ type: 'subscribe', auctionId: 'a1' })
    })

    it('a listener that throws does not stop the others', () => {
      const report = vi.fn<(error: unknown) => void>()
      vi.stubGlobal('reportError', report)
      const seen: string[] = []
      const stopA = onAuctionAnnounced(() => {
        throw new Error('boom')
      })
      const stopB = onAuctionAnnounced(({ auctionId }) => seen.push(auctionId))
      emitAuctionAnnouncement({ auctionId: 'a9', status: 'live' })
      expect(seen).toEqual(['a9'])
      expect(report).toHaveBeenCalledTimes(1)
      stopA()
      stopB()
      vi.unstubAllGlobals()
    })
  })
})

describe('M4 team messages', () => {
  it('passes access messages to onAccess (permissions default to none)', () => {
    const onAccess = vi.fn<(message: AccessMessage) => void>()
    const { client, last } = setup({ onAccess })
    client.hold()
    last().open()
    last().receive({
      type: 'access',
      streamerId: 'u-alice',
      role: 'moderator',
      permissions: ['placeBids', 'editLots'],
      preset: 'helper',
    })
    last().receive({ type: 'access', streamerId: 'u-alice', role: 'none' })
    last().receive({ type: 'access', role: 'none' }) // no streamer: ignored
    expect(onAccess.mock.calls).toEqual([
      [
        {
          streamerId: 'u-alice',
          role: 'moderator',
          permissions: ['placeBids', 'editLots'],
          preset: 'helper',
        },
      ],
      [{ streamerId: 'u-alice', role: 'none', permissions: [] }],
    ])
  })

  it('passes moderators messages to onModeratorsChanged', () => {
    const onModeratorsChanged = vi.fn<(message: ModeratorsMessage) => void>()
    const { client, last } = setup({ onModeratorsChanged })
    client.hold()
    last().open()
    last().receive({ type: 'moderators', streamerId: 'u-me' })
    last().receive({ type: 'moderators' }) // no streamer: ignored
    expect(onModeratorsChanged.mock.calls).toEqual([[{ streamerId: 'u-me' }]])
  })

  it('passes team messages to onTeam', () => {
    const onTeam = vi.fn<(message: TeamMessage) => void>()
    const { client, last } = setup({ onTeam })
    client.subscribe('a1', subscriber())
    last().open()
    const team = [
      { userId: 'u-alice', name: 'Alice', role: 'streamer' },
      { userId: 'u-bob', name: 'Bob', role: 'moderator' },
    ]
    last().receive({ type: 'team', auctionId: 'a1', team })
    last().receive({ type: 'team', team }) // no auction: ignored
    expect(onTeam.mock.calls).toEqual([[{ auctionId: 'a1', team }]])
  })

  it('a forbidden error ends that subscription: onError, and it is not resent after a reconnect', async () => {
    const { client, last, onError } = setup()
    const gone = subscriber()
    const kept = subscriber()
    const stopGone = client.subscribe('a1', gone)
    client.subscribe('a2', kept)
    last().open()
    last().receive(snapshot('a1', 3))
    last().receive(snapshot('a2', 5))

    last().receive({ type: 'error', auctionId: 'a1', code: 'forbidden', message: 'revoked' })
    expect(gone.onError).toHaveBeenCalledWith({ code: 'forbidden', message: 'revoked' })
    expect(onError).not.toHaveBeenCalled()
    // Frames for it are no longer delivered.
    last().receive(events('a1', 4))
    expect(gone.onEvents).not.toHaveBeenCalled()
    // Leaving afterwards sends nothing: the server forgot it already.
    const sentBefore = last().sent.length
    stopGone()
    expect(last().sent).toHaveLength(sentBefore)

    last().serverClose(1006)
    await vi.advanceTimersByTimeAsync(250)
    last().open()
    expect(subscribes(last())).toEqual([{ type: 'subscribe', auctionId: 'a2', afterSeq: 5 }])
    // The same auction can be followed again later.
    expect(() => client.subscribe('a1', subscriber())).not.toThrow()
  })

  it('other subscription errors keep the subscription (resent on reconnect)', async () => {
    const { client, last } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub)
    last().open()
    last().receive({ type: 'error', auctionId: 'a1', code: 'busy', message: '' })
    expect(sub.onError).toHaveBeenCalledWith({ code: 'busy', message: '' })
    last().serverClose(1006)
    await vi.advanceTimersByTimeAsync(250)
    last().open()
    expect(subscribes(last())).toEqual([{ type: 'subscribe', auctionId: 'a1' }])
  })

  it('a forbidden error for the last subscription lets the idle socket close', () => {
    const { client, last } = setup({ idleCloseMs: 100 })
    client.subscribe('a1', subscriber())
    last().open()
    last().receive({ type: 'error', auctionId: 'a1', code: 'forbidden', message: '' })
    vi.advanceTimersByTime(100)
    expect(client.status.value).toBe('idle')
  })

  describe('auction and settings messages carry streamerId (R7)', () => {
    function routed(userId: string | undefined) {
      const onAuctionAnnounced = vi.fn<(a: AuctionAnnouncement) => void>()
      const onModeratedChange = vi.fn<(change: ModeratedChange) => void>()
      const ctx = setup({ onAuctionAnnounced, onModeratedChange, userId: () => userId })
      ctx.client.hold()
      ctx.last().open()
      return { ...ctx, onAuctionAnnounced, onModeratedChange }
    }

    it('the own messages (no streamerId, or the user’s own id) go to the own callbacks', () => {
      const { last, onAuctionAnnounced, onSettingsChanged, onModeratedChange } = routed('u-me')
      last().receive({ type: 'auction', auctionId: 'a1', status: 'live' })
      last().receive({ type: 'auction', auctionId: 'a2', status: 'ended', streamerId: 'u-me' })
      last().receive({ type: 'settings', version: 4 })
      last().receive({ type: 'settings', version: 5, streamerId: 'u-me' })
      expect(onAuctionAnnounced.mock.calls).toEqual([
        [{ auctionId: 'a1', status: 'live' }],
        [{ auctionId: 'a2', status: 'ended' }],
      ])
      expect(onSettingsChanged.mock.calls).toEqual([[4], [5]])
      expect(onModeratedChange).not.toHaveBeenCalled()
    })

    it('a moderated streamer’s messages go to onModeratedChange only', () => {
      const { last, onAuctionAnnounced, onSettingsChanged, onModeratedChange } = routed('u-me')
      last().receive({ type: 'auction', auctionId: 'a9', status: 'live', streamerId: 'u-alice' })
      last().receive({ type: 'settings', version: 7, streamerId: 'u-alice' })
      expect(onAuctionAnnounced).not.toHaveBeenCalled()
      expect(onSettingsChanged).not.toHaveBeenCalled()
      expect(onModeratedChange.mock.calls).toEqual([
        [{ streamerId: 'u-alice', type: 'auction', auctionId: 'a9', status: 'live' }],
        [{ streamerId: 'u-alice', type: 'settings', version: 7 }],
      ])
    })

    it('without a known user id every message counts as the user’s own (as before M4)', () => {
      const { last, onAuctionAnnounced, onModeratedChange } = routed(undefined)
      last().receive({ type: 'auction', auctionId: 'a9', status: 'live', streamerId: 'u-alice' })
      expect(onAuctionAnnounced).toHaveBeenCalledWith({ auctionId: 'a9', status: 'live' })
      expect(onModeratedChange).not.toHaveBeenCalled()
    })
  })

  it('module-level emitters reach their listeners', () => {
    const access = vi.fn<(message: AccessMessage) => void>()
    const team = vi.fn<(message: TeamMessage) => void>()
    const moderated = vi.fn<(change: ModeratedChange) => void>()
    const moderators = vi.fn<(message: ModeratorsMessage) => void>()
    const stops = [
      onAccess(access),
      onTeam(team),
      onModeratedChange(moderated),
      onModeratorsChanged(moderators),
    ]
    emitAccess({ streamerId: 'u-alice', role: 'none', permissions: [] })
    emitModeratorsChanged({ streamerId: 'u-me' })
    emitTeam({ auctionId: 'a1', team: [] })
    emitModeratedChange({ streamerId: 'u-alice', type: 'settings', version: 2 })
    for (const stop of stops) stop()
    emitAccess({ streamerId: 'u-alice', role: 'none', permissions: [] })
    emitModeratorsChanged({ streamerId: 'u-me' })
    expect(access).toHaveBeenCalledTimes(1)
    expect(moderators.mock.calls).toEqual([[{ streamerId: 'u-me' }]])
    expect(team).toHaveBeenCalledWith({ auctionId: 'a1', team: [] })
    expect(moderated).toHaveBeenCalledWith({ streamerId: 'u-alice', type: 'settings', version: 2 })
  })

  it('the signed-in user id set for the tab routes the shared client’s messages', () => {
    setRealtimeUserId('u-me')
    expect(realtimeUserId()).toBe('u-me')
    setRealtimeUserId(undefined)
    expect(realtimeUserId()).toBeUndefined()
  })
})
