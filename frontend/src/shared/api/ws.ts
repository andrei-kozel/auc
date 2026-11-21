/**
 * Privileged realtime client (ADR-0005): one WebSocket per tab, shared by every auction the tab
 * follows. Connects lazily on the first subscription, reconnects with exponential backoff and
 * full jitter, resumes each auction with `afterSeq`, and delivers events strictly in seq order.
 *
 * Usage (one consumer per auction, normally the auction store):
 *
 *   const stop = getRealtimeClient().subscribe(auctionId, {
 *     onEvent: (event, seq) => apply(event),
 *     onResync: async () => (await reloadSnapshot()).seq,
 *   }, { afterSeq: snapshot.seq })
 */
import { readonly, shallowRef, type Ref } from 'vue'
import { CodeUnauthorized } from './generated/dto'
import {
  CloseForbidden,
  CloseResync,
  CloseServiceRestart,
  CloseUnauthorized,
  MsgError,
  MsgEvent,
  MsgHello,
  MsgSubscribe,
  MsgSubscribed,
  MsgUnsubscribe,
  type ClientMessage,
  type CloseReason,
  type ServerMessage,
} from './generated/realtime'
import { api, isApiError } from './http'

export type ConnectionStatus =
  /** No socket and nothing to connect for. */
  | 'idle'
  /** First connection attempt since idle. */
  | 'connecting'
  | 'open'
  /** Lost the connection; waiting for the next attempt or attempting. */
  | 'reconnecting'
  /** Closed with 4401 or refused before upgrade: the session ended. Call `reconnect()` after login. */
  | 'unauthorized'
  /** Closed with 4403: permissions were revoked. Subscriptions were dropped. */
  | 'forbidden'

export interface RealtimeError {
  code: string
  message: string
}

export interface AuctionSubscriber {
  /** The next event of the auction: always `seq = previous + 1` once a baseline seq is known. */
  onEvent(event: unknown, seq: number): void
  /**
   * Events were lost (a seq gap, or the server closed with 4008). Reload the auction snapshot
   * and resolve with its seq; delivery resumes after it. No events are delivered until this
   * settles. A rejection is retried with backoff.
   */
  onResync(): Promise<number>
  /** The server accepted the subscription. `seq` is its current seq when it sends one. */
  onSubscribed?(seq: number | undefined): void
  /** An `error` message for this auction (e.g. `forbidden`, `not_found`, `rate_limited`). */
  onError?(error: RealtimeError): void
  /** The socket was closed with 4403. The subscription is already removed. */
  onForbidden?(): void
}

export interface SubscribeOptions {
  /** Seq of the snapshot the consumer already has; the server sends events after it. */
  afterSeq?: number
}

/** The part of the browser WebSocket the client uses (so tests can pass a fake). */
export interface WebSocketLike {
  onopen: ((event: Event) => void) | null
  onmessage: ((event: MessageEvent) => void) | null
  onclose: ((event: CloseEvent) => void) | null
  onerror: ((event: Event) => void) | null
  send(data: string): void
  close(code?: number, reason?: string): void
}

export interface BackoffOptions {
  /** Cap of the first retry (ms). */
  baseMs: number
  /** Largest cap (ms). */
  maxMs: number
  /** A connection open at least this long resets the backoff (ms). */
  stableMs: number
}

export interface RealtimeClientOptions {
  /** Default: `/ws` on the page's origin (ws: or wss:). */
  url?: string | (() => string)
  createSocket?: (url: string) => WebSocketLike
  backoff?: Partial<BackoffOptions>
  /** Close the socket this long after the last subscription goes (ms). */
  idleCloseMs?: number
  random?: () => number
  now?: () => number
  /**
   * Called when a connection fails before it opens, to tell a 401 on the upgrade (which a
   * browser cannot see) from a network error. Resolve `false` when the session is gone.
   * Default: `GET /api/v1/me`, false only on 401.
   */
  checkSession?: () => Promise<boolean>
  /** The session ended (4401 or a 401 on upgrade). Ask the user to log in again. */
  onUnauthorized?: () => void
  /** The socket was closed with 4403. */
  onForbidden?: () => void
  /** An `error` message that is not about a subscribed auction. */
  onError?: (error: RealtimeError) => void
  /** Where exceptions thrown by subscriber callbacks go. Default: `reportError`. */
  reportError?: (error: unknown) => void
}

export interface RealtimeClient {
  readonly status: Readonly<Ref<ConnectionStatus>>
  /**
   * Follows an auction until the returned function is called. One subscriber per auction id;
   * subscribing twice throws.
   */
  subscribe(
    auctionId: string,
    subscriber: AuctionSubscriber,
    options?: SubscribeOptions,
  ): () => void
  /** Current server time (Unix ms), using the offset measured from `hello`. */
  serverNow(): number
  /** Server clock minus client clock (ms); 0 until the first `hello`. */
  clockOffset(): number
  /** Connect now: after re-login (status `unauthorized`), or to skip a backoff wait. */
  reconnect(): void
  /** Close the socket and drop every subscription. */
  close(): void
}

export const defaultBackoff: BackoffOptions = { baseMs: 500, maxMs: 30_000, stableMs: 10_000 }

/**
 * Full-jitter exponential backoff: a random delay in [0, min(maxMs, baseMs · 2^attempt)).
 * `attempt` starts at 0.
 */
export function backoffDelay(
  attempt: number,
  random: () => number = Math.random,
  options: Pick<BackoffOptions, 'baseMs' | 'maxMs'> = defaultBackoff,
): number {
  const cap = Math.min(options.maxMs, options.baseMs * 2 ** Math.min(attempt, 30))
  return Math.floor(random() * cap)
}

function defaultUrl(): string {
  const { protocol, host } = window.location
  return `${protocol === 'https:' ? 'wss:' : 'ws:'}//${host}/ws`
}

async function defaultCheckSession(): Promise<boolean> {
  try {
    await api.get('/api/v1/me')
    return true
  } catch (error) {
    return !isApiError(error, CodeUnauthorized)
  }
}

function defaultReportError(error: unknown): void {
  if (typeof globalThis.reportError === 'function') globalThis.reportError(error)
  else console.error(error)
}

function parseReconnectIn(reason: string): number | undefined {
  try {
    const parsed = JSON.parse(reason) as Partial<CloseReason>
    const ms = parsed.reconnectInMs
    return typeof ms === 'number' && Number.isFinite(ms) && ms >= 0 ? ms : undefined
  } catch {
    return undefined
  }
}

function parseMessage(data: unknown): ServerMessage | undefined {
  if (typeof data !== 'string') return undefined
  try {
    const parsed = JSON.parse(data) as unknown
    if (
      typeof parsed === 'object' &&
      parsed !== null &&
      typeof (parsed as ServerMessage).type === 'string'
    )
      return parsed as ServerMessage
  } catch {
    /* ignore malformed frames */
  }
  return undefined
}

interface Subscription {
  auctionId: string
  subscriber: AuctionSubscriber
  lastSeq: number | undefined
  resyncing: boolean
  resyncAttempt: number
  resyncTimer: ReturnType<typeof setTimeout> | undefined
  /** The socket the subscribe message went out on, if any. */
  sentOn: WebSocketLike | undefined
}

export function createRealtimeClient(options: RealtimeClientOptions = {}): RealtimeClient {
  const backoff = { ...defaultBackoff, ...options.backoff }
  const idleCloseMs = options.idleCloseMs ?? 5_000
  const random = options.random ?? Math.random
  const now = options.now ?? (() => Date.now())
  const createSocket = options.createSocket ?? ((url: string) => new WebSocket(url))
  const checkSession = options.checkSession ?? defaultCheckSession
  const report = options.reportError ?? defaultReportError
  const resolveUrl = () =>
    typeof options.url === 'function' ? options.url() : (options.url ?? defaultUrl())

  const status = shallowRef<ConnectionStatus>('idle')
  const subs = new Map<string, Subscription>()

  let socket: WebSocketLike | undefined
  let socketOpen = false
  let openedAt = 0
  let attempt = 0
  let offset = 0
  let unauthorized = false
  /** Bumped whenever pending async work (session checks) must be ignored. */
  let generation = 0
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined
  let idleTimer: ReturnType<typeof setTimeout> | undefined

  function safely(fn: () => void): void {
    try {
      fn()
    } catch (error) {
      report(error)
    }
  }

  function send(message: ClientMessage): void {
    if (socket && socketOpen) socket.send(JSON.stringify(message))
  }

  function sendSubscribe(sub: Subscription): void {
    if (!socket || !socketOpen) return
    const message: ClientMessage = { type: MsgSubscribe, auctionId: sub.auctionId }
    if (sub.lastSeq !== undefined) message.afterSeq = sub.lastSeq
    send(message)
    sub.sentOn = socket
  }

  function clearReconnect(): void {
    if (reconnectTimer !== undefined) clearTimeout(reconnectTimer)
    reconnectTimer = undefined
    window.removeEventListener('online', onOnline)
  }

  function clearIdle(): void {
    if (idleTimer !== undefined) clearTimeout(idleTimer)
    idleTimer = undefined
  }

  function detach(ws: WebSocketLike): void {
    ws.onopen = null
    ws.onmessage = null
    ws.onclose = null
    ws.onerror = null
  }

  function closeSocket(): void {
    const ws = socket
    socket = undefined
    socketOpen = false
    for (const sub of subs.values()) sub.sentOn = undefined
    if (!ws) return
    detach(ws)
    try {
      ws.close(1000)
    } catch {
      /* already closed */
    }
  }

  function onOnline(): void {
    if (reconnectTimer === undefined) return
    clearReconnect()
    connect()
  }

  function scheduleReconnect(delay: number): void {
    clearReconnect()
    status.value = 'reconnecting'
    reconnectTimer = setTimeout(() => {
      reconnectTimer = undefined
      window.removeEventListener('online', onOnline)
      connect()
    }, delay)
    window.addEventListener('online', onOnline)
  }

  function scheduleBackoff(): void {
    scheduleReconnect(backoffDelay(attempt, random, backoff))
    attempt += 1
  }

  function connect(): void {
    clearReconnect()
    if (socket || unauthorized) return
    if (subs.size === 0) {
      status.value = 'idle'
      return
    }
    if (status.value !== 'reconnecting') status.value = 'connecting'
    const ws = createSocket(resolveUrl())
    socket = ws
    socketOpen = false
    ws.onopen = () => {
      if (socket !== ws) return
      socketOpen = true
      openedAt = now()
      status.value = 'open'
      for (const sub of subs.values()) if (!sub.resyncing) sendSubscribe(sub)
    }
    ws.onmessage = (event) => {
      if (socket === ws) handleMessage(event.data)
    }
    ws.onerror = () => {
      /* a close event always follows */
    }
    ws.onclose = (event) => {
      if (socket === ws) handleClose(event.code, event.reason)
    }
  }

  function ensureConnected(): void {
    clearIdle()
    if (unauthorized || socket || reconnectTimer !== undefined) return
    connect()
  }

  function goUnauthorized(): void {
    clearReconnect()
    unauthorized = true
    status.value = 'unauthorized'
    if (options.onUnauthorized) safely(options.onUnauthorized)
  }

  function goForbidden(): void {
    clearReconnect()
    const dropped = [...subs.values()]
    subs.clear()
    for (const sub of dropped) {
      if (sub.resyncTimer !== undefined) clearTimeout(sub.resyncTimer)
    }
    status.value = 'forbidden'
    for (const sub of dropped)
      if (sub.subscriber.onForbidden) safely(() => sub.subscriber.onForbidden?.())
    if (options.onForbidden) safely(options.onForbidden)
  }

  function handleClose(code: number, reason: string): void {
    const wasOpen = socketOpen
    const ws = socket
    socket = undefined
    socketOpen = false
    if (ws) detach(ws)
    for (const sub of subs.values()) sub.sentOn = undefined
    if (wasOpen && now() - openedAt >= backoff.stableMs) attempt = 0

    if (code === CloseUnauthorized) return goUnauthorized()
    if (code === CloseForbidden) return goForbidden()
    if (subs.size === 0) {
      clearIdle()
      status.value = 'idle'
      return
    }

    switch (code) {
      case CloseServiceRestart: {
        const hinted = parseReconnectIn(reason)
        if (hinted === undefined) scheduleBackoff()
        else scheduleReconnect(hinted)
        return
      }
      case CloseResync:
        for (const sub of subs.values()) startResync(sub)
        scheduleBackoff()
        return
      default:
        if (wasOpen) {
          scheduleBackoff()
          return
        }
        // Failed before the upgrade: a browser cannot see a 401 there, so ask the API.
        status.value = 'reconnecting'
        void probeSession()
    }
  }

  async function probeSession(): Promise<void> {
    const current = ++generation
    let alive = true
    try {
      alive = await checkSession()
    } catch {
      alive = true
    }
    if (current !== generation || socket || unauthorized || subs.size === 0) return
    if (alive) scheduleBackoff()
    else goUnauthorized()
  }

  function handleMessage(data: unknown): void {
    const message = parseMessage(data)
    if (!message) return
    switch (message.type) {
      case MsgHello:
        if (typeof message.serverTime === 'number') offset = message.serverTime - now()
        return
      case MsgSubscribed: {
        const sub = message.auctionId ? subs.get(message.auctionId) : undefined
        if (!sub) return
        const seq = typeof message.seq === 'number' ? message.seq : undefined
        if (sub.lastSeq === undefined && seq !== undefined) sub.lastSeq = seq
        if (sub.subscriber.onSubscribed) safely(() => sub.subscriber.onSubscribed?.(seq))
        return
      }
      case MsgEvent: {
        const sub = message.auctionId ? subs.get(message.auctionId) : undefined
        if (sub && typeof message.seq === 'number') deliver(sub, message.seq, message.event)
        return
      }
      case MsgError: {
        const error = { code: message.code ?? 'unknown', message: message.message ?? '' }
        const sub = message.auctionId ? subs.get(message.auctionId) : undefined
        if (sub) {
          if (sub.subscriber.onError) safely(() => sub.subscriber.onError?.(error))
        } else if (options.onError) {
          safely(() => options.onError?.(error))
        }
        return
      }
    }
  }

  function deliver(sub: Subscription, seq: number, event: unknown): void {
    if (sub.resyncing) return
    if (sub.lastSeq !== undefined) {
      if (seq <= sub.lastSeq) return
      if (seq !== sub.lastSeq + 1) return startResync(sub)
    }
    sub.lastSeq = seq
    safely(() => sub.subscriber.onEvent(event, seq))
  }

  function startResync(sub: Subscription): void {
    if (sub.resyncing) return
    sub.resyncing = true
    sub.resyncAttempt = 0
    void runResync(sub)
  }

  async function runResync(sub: Subscription): Promise<void> {
    sub.resyncTimer = undefined
    let seq: number
    try {
      seq = await sub.subscriber.onResync()
      if (typeof seq !== 'number' || !Number.isFinite(seq))
        throw new TypeError('onResync must resolve with a seq')
    } catch (error) {
      if (subs.get(sub.auctionId) !== sub) return
      report(error)
      const delay = backoffDelay(sub.resyncAttempt, random, backoff)
      sub.resyncAttempt += 1
      sub.resyncTimer = setTimeout(() => void runResync(sub), delay)
      return
    }
    if (subs.get(sub.auctionId) !== sub) return
    sub.lastSeq = seq
    sub.resyncing = false
    if (!socket || !socketOpen) return
    // Restart the server subscription so it replays from the snapshot's seq.
    if (sub.sentOn === socket) send({ type: MsgUnsubscribe, auctionId: sub.auctionId })
    sendSubscribe(sub)
  }

  function subscribe(
    auctionId: string,
    subscriber: AuctionSubscriber,
    subscribeOptions: SubscribeOptions = {},
  ): () => void {
    if (subs.has(auctionId)) throw new Error(`realtime: already subscribed to ${auctionId}`)
    const sub: Subscription = {
      auctionId,
      subscriber,
      lastSeq: subscribeOptions.afterSeq,
      resyncing: false,
      resyncAttempt: 0,
      resyncTimer: undefined,
      sentOn: undefined,
    }
    subs.set(auctionId, sub)
    if (socketOpen) {
      clearIdle()
      sendSubscribe(sub)
    } else {
      ensureConnected()
    }

    return () => {
      if (subs.get(auctionId) !== sub) return
      subs.delete(auctionId)
      if (sub.resyncTimer !== undefined) clearTimeout(sub.resyncTimer)
      if (socket && sub.sentOn === socket) send({ type: MsgUnsubscribe, auctionId })
      if (subs.size > 0) return
      if (reconnectTimer !== undefined) {
        clearReconnect()
        status.value = 'idle'
      }
      if (socket) {
        clearIdle()
        idleTimer = setTimeout(() => {
          idleTimer = undefined
          if (subs.size > 0) return
          closeSocket()
          status.value = 'idle'
        }, idleCloseMs)
      }
    }
  }

  function reconnect(): void {
    generation += 1
    unauthorized = false
    attempt = 0
    if (socket) return
    clearReconnect()
    if (subs.size === 0) {
      status.value = 'idle'
      return
    }
    status.value = 'connecting'
    connect()
  }

  function close(): void {
    generation += 1
    clearReconnect()
    clearIdle()
    for (const sub of subs.values()) {
      if (sub.resyncTimer !== undefined) clearTimeout(sub.resyncTimer)
    }
    subs.clear()
    closeSocket()
    unauthorized = false
    attempt = 0
    status.value = 'idle'
  }

  return {
    status: readonly(status),
    subscribe,
    serverNow: () => now() + offset,
    clockOffset: () => offset,
    reconnect,
    close,
  }
}

let shared: RealtimeClient | undefined

/** The tab's realtime client (created on first use; it connects only when something subscribes). */
export function getRealtimeClient(): RealtimeClient {
  shared ??= createRealtimeClient()
  return shared
}
