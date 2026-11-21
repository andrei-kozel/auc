import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest'
import {
  backoffDelay,
  createRealtimeClient,
  type RealtimeError,
  type RealtimeClientOptions,
  type WebSocketLike,
} from '../ws'
import type { ClientMessage, ServerMessage } from '../generated/realtime'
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

  receive(message: ServerMessage): void {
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
    reportError,
    ...options,
  })
  const last = () => {
    const socket = lastOf(sockets)
    if (!socket) throw new Error('no socket yet')
    return socket
  }
  return { client, sockets, last, checkSession, onUnauthorized, onForbidden, onError, reportError }
}

interface MockSubscriber {
  onEvent: Mock<(event: unknown, seq: number) => void>
  onResync: Mock<() => Promise<number>>
  onSubscribed: Mock<(seq: number | undefined) => void>
  onError: Mock<(error: RealtimeError) => void>
  onForbidden: Mock<() => void>
}

function subscriber(overrides: Partial<MockSubscriber> = {}): MockSubscriber {
  return {
    onEvent: vi.fn<MockSubscriber['onEvent']>(),
    onResync: vi.fn<() => Promise<number>>(async () => 0),
    onSubscribed: vi.fn<(seq: number | undefined) => void>(),
    onError: vi.fn<(error: RealtimeError) => void>(),
    onForbidden: vi.fn<() => void>(),
    ...overrides,
  }
}

const seqs = (sub: MockSubscriber) => sub.onEvent.mock.calls.map(([, seq]) => seq)

const event = (auctionId: string, seq: number): ServerMessage => ({
  type: 'event',
  auctionId,
  seq,
  event: { kind: 'test', seq },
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

    client.subscribe('a3', subscriber(), { afterSeq: 0 })
    expect(lastOf(last().sent)).toEqual({ type: 'subscribe', auctionId: 'a3', afterSeq: 0 })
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

  it('delivers events in seq order and drops duplicates and old events', () => {
    const { client, last } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub, { afterSeq: 3 })
    last().open()

    last().receive(event('a1', 3))
    last().receive(event('a1', 4))
    last().receive(event('a1', 4))
    last().receive(event('a1', 2))
    last().receive(event('a1', 5))
    last().receive(event('other', 6))

    expect(seqs(sub)).toEqual([4, 5])
    expect(sub.onEvent).toHaveBeenCalledWith({ kind: 'test', seq: 4 }, 4)
    expect(sub.onResync).not.toHaveBeenCalled()
  })

  it('takes the first event as the baseline when nothing else is known', () => {
    const { client, last } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub)
    last().open()
    last().receive(event('a1', 40))
    last().receive(event('a1', 41))
    expect(seqs(sub)).toEqual([40, 41])
  })

  it('uses the seq from subscribed as the baseline when it has none', () => {
    const { client, last } = setup()
    const sub = subscriber()
    client.subscribe('a1', sub)
    last().open()
    last().receive({ type: 'subscribed', auctionId: 'a1', seq: 10 })
    expect(sub.onSubscribed).toHaveBeenCalledWith(10)
    last().receive(event('a1', 10))
    last().receive(event('a1', 11))
    expect(seqs(sub)).toEqual([11])
  })

  it('resyncs on a gap: holds events, then restarts the subscription after the snapshot', async () => {
    const { client, last } = setup()
    const snapshot = deferred<number>()
    const sub = subscriber({ onResync: vi.fn<() => Promise<number>>(() => snapshot.promise) })
    client.subscribe('a1', sub, { afterSeq: 1 })
    last().open()

    last().receive(event('a1', 2))
    last().receive(event('a1', 4)) // 3 is missing
    expect(sub.onResync).toHaveBeenCalledTimes(1)

    last().receive(event('a1', 5))
    last().receive(event('a1', 7)) // another gap while resyncing: no second resync
    expect(sub.onResync).toHaveBeenCalledTimes(1)
    expect(seqs(sub)).toEqual([2])

    snapshot.resolve(5)
    await vi.advanceTimersByTimeAsync(0)
    expect(last().sent.slice(-2)).toEqual([
      { type: 'unsubscribe', auctionId: 'a1' },
      { type: 'subscribe', auctionId: 'a1', afterSeq: 5 },
    ])

    last().receive(event('a1', 5))
    last().receive(event('a1', 6))
    last().receive(event('a1', 7))
    expect(seqs(sub)).toEqual([2, 6, 7])
  })

  it('drops in-flight events of the old subscription after a resync instead of resyncing again', async () => {
    const { client, last } = setup()
    const sub = subscriber({ onResync: vi.fn<() => Promise<number>>(async () => 5) })
    client.subscribe('a1', sub, { afterSeq: 1 })
    last().open()
    last().receive(event('a1', 2))
    last().receive(event('a1', 4)) // 3 is missing
    await vi.advanceTimersByTimeAsync(0)
    expect(sub.onResync).toHaveBeenCalledTimes(1)
    expect(last().sent.slice(-2)).toEqual([
      { type: 'unsubscribe', auctionId: 'a1' },
      { type: 'subscribe', auctionId: 'a1', afterSeq: 5 },
    ])

    // Still on the wire from the old subscription: past the snapshot, but not a real gap.
    last().receive(event('a1', 8))
    last().receive(event('a1', 9))
    await vi.advanceTimersByTimeAsync(0)
    expect(sub.onResync).toHaveBeenCalledTimes(1)

    last().receive({ type: 'subscribed', auctionId: 'a1', seq: 9 })
    for (const seq of [6, 7, 8, 9]) last().receive(event('a1', seq))
    expect(seqs(sub)).toEqual([2, 6, 7, 8, 9])

    // Once the new subscription answered, a gap is a gap again.
    last().receive(event('a1', 11))
    expect(sub.onResync).toHaveBeenCalledTimes(2)
  })

  it('stops dropping gaps after a resync once a contiguous event arrives', async () => {
    const { client, last } = setup()
    const sub = subscriber({ onResync: vi.fn<() => Promise<number>>(async () => 5) })
    client.subscribe('a1', sub, { afterSeq: 1 })
    last().open()
    last().receive(event('a1', 3))
    await vi.advanceTimersByTimeAsync(0)
    last().receive(event('a1', 6))
    last().receive(event('a1', 8))
    expect(seqs(sub)).toEqual([6])
    expect(sub.onResync).toHaveBeenCalledTimes(2)
  })

  it('stops dropping gaps after a resync when the socket closes', async () => {
    const { client, last } = setup()
    const sub = subscriber({ onResync: vi.fn<() => Promise<number>>(async () => 5) })
    client.subscribe('a1', sub, { afterSeq: 1 })
    last().open()
    last().receive(event('a1', 3))
    await vi.advanceTimersByTimeAsync(0)
    last().serverClose(1006)
    await vi.advanceTimersByTimeAsync(250)
    last().open()
    expect(subscribes(last())).toEqual([{ type: 'subscribe', auctionId: 'a1', afterSeq: 5 }])
    last().receive(event('a1', 7))
    expect(sub.onResync).toHaveBeenCalledTimes(2)
  })

  it('retries a failed snapshot reload with backoff', async () => {
    const { client, last, reportError } = setup()
    const onResync = vi
      .fn<() => Promise<number>>()
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(9)
    const sub = subscriber({ onResync })
    client.subscribe('a1', sub, { afterSeq: 1 })
    last().open()
    last().receive(event('a1', 3))

    await vi.advanceTimersByTimeAsync(0)
    expect(onResync).toHaveBeenCalledTimes(1)
    expect(reportError).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(249)
    expect(onResync).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(onResync).toHaveBeenCalledTimes(2)
    expect(lastOf(last().sent)).toEqual({ type: 'subscribe', auctionId: 'a1', afterSeq: 9 })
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
    last().receive(event('a1', 4))
    last().receive(event('a1', 5))
    last().receive(event('a2', 20))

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
    last().receive(event('a1', 2))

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

  it('4008: asks every auction to reload, reconnects, and resubscribes after each reload', async () => {
    const { client, sockets, last } = setup()
    const slow = deferred<number>()
    const a1 = subscriber({ onResync: vi.fn<() => Promise<number>>(async () => 50) })
    const a2 = subscriber({ onResync: vi.fn<() => Promise<number>>(() => slow.promise) })
    client.subscribe('a1', a1, { afterSeq: 10 })
    client.subscribe('a2', a2, { afterSeq: 20 })
    last().open()

    last().serverClose(4008, 'slow consumer')
    expect(a1.onResync).toHaveBeenCalledTimes(1)
    expect(a2.onResync).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(250)
    expect(sockets).toHaveLength(2)
    last().open()
    // a1 reloaded before the reconnect; a2 has not finished yet.
    expect(subscribes(last())).toEqual([{ type: 'subscribe', auctionId: 'a1', afterSeq: 50 }])

    last().receive(event('a2', 30)) // ignored until a2's reload settles
    slow.resolve(31)
    await vi.advanceTimersByTimeAsync(0)
    expect(subscribes(last())).toEqual([
      { type: 'subscribe', auctionId: 'a1', afterSeq: 50 },
      { type: 'subscribe', auctionId: 'a2', afterSeq: 31 },
    ])
    expect(last().sent).not.toContainEqual({ type: 'unsubscribe', auctionId: 'a2' })
    last().receive(event('a2', 32))
    expect(seqs(a2)).toEqual([32])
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

  it('4401 pauses snapshot retries; reconnect() restarts them', async () => {
    const { client, last } = setup()
    const onResync = vi
      .fn<() => Promise<number>>()
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue(9)
    const sub = subscriber({ onResync })
    client.subscribe('a1', sub, { afterSeq: 1 })
    last().open()
    last().receive(event('a1', 3))
    await vi.advanceTimersByTimeAsync(0)
    expect(onResync).toHaveBeenCalledTimes(1) // retry scheduled in 250 ms

    last().serverClose(4401, 'session ended')
    await vi.advanceTimersByTimeAsync(60_000)
    expect(onResync).toHaveBeenCalledTimes(1)

    client.reconnect()
    await vi.advanceTimersByTimeAsync(0)
    expect(onResync).toHaveBeenCalledTimes(2)
    last().open()
    expect(subscribes(last())).toEqual([{ type: 'subscribe', auctionId: 'a1', afterSeq: 9 }])
  })

  it('does not reschedule a snapshot reload that fails while unauthorized', async () => {
    const { client, last } = setup()
    const reload = deferred<number>()
    const onResync = vi
      .fn<() => Promise<number>>()
      .mockReturnValueOnce(reload.promise)
      .mockResolvedValue(4)
    client.subscribe('a1', subscriber({ onResync }), { afterSeq: 1 })
    last().open()
    last().receive(event('a1', 3))
    last().serverClose(4401, 'session ended')
    reload.reject(new Error('401'))
    await vi.advanceTimersByTimeAsync(60_000)
    expect(onResync).toHaveBeenCalledTimes(1)

    client.reconnect()
    await vi.advanceTimersByTimeAsync(0)
    expect(onResync).toHaveBeenCalledTimes(2)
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

  it('replaces a socket that lived through an offline spell when the browser is back online', () => {
    const { client, sockets, last } = setup()
    client.subscribe('a1', subscriber(), { afterSeq: 3 })
    const first = last()
    first.open()
    first.receive(event('a1', 4))

    window.dispatchEvent(new Event('offline'))
    expect(client.status.value).toBe('open') // nothing to do until we are back
    window.dispatchEvent(new Event('online'))
    expect(first.closedWith).toEqual({ code: 1000, reason: undefined })
    expect(sockets).toHaveLength(2)
    expect(client.status.value).toBe('reconnecting')

    last().open()
    expect(subscribes(last())).toEqual([{ type: 'subscribe', auctionId: 'a1', afterSeq: 4 }])
    first.serverClose(1006) // the old socket's late close is ignored
    expect(client.status.value).toBe('open')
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
    last().receive(event('a1', 1))
    expect(sub.onEvent).toHaveBeenCalledTimes(1)
  })

  it('reports subscriber exceptions without breaking delivery', () => {
    const { client, last, reportError } = setup()
    const boom = new Error('boom')
    const sub = subscriber({
      onEvent: vi.fn<(event: unknown, seq: number) => void>((_event, seq) => {
        if (seq === 1) throw boom
      }),
    })
    client.subscribe('a1', sub)
    last().open()
    last().receive(event('a1', 1))
    last().receive(event('a1', 2))
    expect(reportError).toHaveBeenCalledWith(boom)
    expect(sub.onEvent).toHaveBeenCalledTimes(2)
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
    socket.receive(event('a1', 1))
    socket.serverClose(1006)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(sub.onEvent).not.toHaveBeenCalled()
    expect(sockets).toHaveLength(1)
  })
})
