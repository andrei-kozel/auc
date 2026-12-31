/**
 * Privileged realtime client (ADR-0005, M1 design §6–§7.1): one WebSocket per tab, shared by
 * every auction the tab follows. Connects lazily on the first subscription, reconnects with
 * exponential backoff and full jitter, and resumes each auction with `afterSeq`.
 *
 * Per auction the server sends a `snapshot` (the baseline) or an `events` frame (a replay
 * after `afterSeq`), then one `events` frame per commit batch. The client delivers events
 * strictly in seq order; on a gap it resyncs by re-subscribing without `afterSeq`, which makes
 * the server send a fresh snapshot (no REST call).
 *
 * Usage (one consumer per auction, normally the auction store):
 *
 *   const stop = getRealtimeClient().subscribe(auctionId, {
 *     onSnapshot: (state, seq) => replace(state),
 *     onEvents: (events) => apply(events),
 *   })
 */
import { readonly, shallowRef, type Ref } from 'vue'
import {
  CloseForbidden,
  CloseResync,
  CloseServiceRestart,
  CloseUnauthorized,
  ErrCodeBadRequest,
  ErrCodeForbidden,
  MsgAuction,
  MsgError,
  MsgHello,
  MsgSubscribe,
  MsgUnsubscribe,
  type ClientMessage,
  type CloseReason,
} from './generated/realtime'
import {
  MsgAccess,
  MsgEvents,
  MsgIntegrations,
  MsgModerators,
  MsgRedemptions,
  MsgSettings,
  MsgSnapshot,
  MsgTeam,
  MsgWheel,
  type AuctionState,
  type LiveEvent,
  type Spin,
  type WheelGame,
  type TeamMember,
} from './contract'
import type { PermissionName } from './generated/commands'
import { api, isUnauthorized } from './http'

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
  /**
   * A full state (on first subscribe, after a resync, or when the resume point is too old).
   * Replaces whatever the consumer had; events continue after `seq`.
   */
  onSnapshot(state: AuctionState, seq: number): void
  /** Consecutive events after the last delivered seq (one call per server frame). */
  onEvents(events: LiveEvent[]): void
  /**
   * An `error` message for this auction (e.g. `forbidden`, `auction_not_found`, `busy`). After
   * `forbidden` the subscription is already removed and is not resent (m4-design §6.2).
   */
  onError?(error: RealtimeError): void
  /** The socket was closed with 4403. The subscription is already removed. */
  onForbidden?(): void
}

/** An `auction` user message: one of the user's auctions went live or ended. */
export interface AuctionAnnouncement {
  auctionId: string
  status: 'live' | 'ended' | string
}

/** A `wheel` user message (M2): the own wheel list changed and/or a new own spin. */
export interface WheelMessage {
  version: number
  spin?: Spin
  /** The own list's game after `spin`, or after it was given up; absent when there is none. */
  game?: WheelGame
}

/**
 * An `access` user message (M4, m4-design §6.2): the user's grant from `streamerId` changed.
 * `role` is `moderator` (with the new permissions and preset) or `none` (the grant ended).
 */
export interface AccessMessage {
  streamerId: string
  role: 'moderator' | 'none' | string
  /** Wire names; empty for `none`. */
  permissions: PermissionName[]
  preset?: string
}

/**
 * A `moderators` user message (M4, m4-design §7.3): the signed-in streamer's own moderators
 * list (grants and invites) changed: someone accepted an invite or left, an import activated,
 * or another tab changed it. Refetch `GET /moderators`.
 */
export interface ModeratorsMessage {
  streamerId: string
}

/** A `team` message (M4): the team of a followed auction's streamer changed. */
export interface TeamMessage {
  auctionId: string
  team: TeamMember[]
}

/**
 * An `auction` or `settings` user message about a streamer the user moderates (M4, R7): its
 * `streamerId` is not the signed-in user. The own board must not react to it.
 */
export interface ModeratedChange {
  streamerId: string
  type: 'auction' | 'settings'
  /** auction: the auction that went live or ended, and how. */
  auctionId?: string
  status?: string
  /** settings: the streamer's new settings version. */
  version?: number
}

/** Any message the server sends (M1 protocol, §6.1; M4 §7.3). */
export interface LiveServerMessage {
  type: string
  serverTime?: number
  heartbeatMs?: number
  auctionId?: string
  seq?: number
  state?: AuctionState
  events?: LiveEvent[]
  version?: number
  status?: string
  code?: string
  message?: string
  /** wheel: a new own spin. */
  spin?: Spin
  /** wheel: the own list's game (M7). */
  game?: WheelGame
  /** auction, settings, access, moderators: whose auction, settings, grant or list it is (M4). */
  streamerId?: string
  /** access: `moderator` or `none`. */
  role?: string
  /** access: the granted permissions (wire names). */
  permissions?: PermissionName[]
  /** access: the preset of those permissions. */
  preset?: string
  /** team: the streamer and the active moderators. */
  team?: TeamMember[]
}

export interface SubscribeOptions {
  /**
   * Seq of the state the consumer already has; the server replays events after it (or sends a
   * snapshot when it cannot). Omit to get a snapshot.
   */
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
  /** Dead-connection detection; see `LivenessOptions`. */
  liveness?: Partial<LivenessOptions>
  random?: () => number
  now?: () => number
  /**
   * Called when a connection fails before it opens, to tell a 401 on the upgrade (which a
   * browser cannot see) from a network error. Resolve `false` when the session is gone.
   * Default: `GET /api/v1/me`, false only on 401 (a 503 or a network error is retried).
   */
  checkSession?: () => Promise<boolean>
  /** The session ended (4401 or a 401 on upgrade). Ask the user to log in again. */
  onUnauthorized?: () => void
  /** The socket was closed with 4403. */
  onForbidden?: () => void
  /** An `error` message that is not about a subscribed auction. */
  onError?: (error: RealtimeError) => void
  /**
   * The signed-in user's id, to tell the own `auction` and `settings` messages from those of a
   * streamer the user moderates (both carry `streamerId` since M4). Unknown (undefined): every
   * such message counts as the own, as before M4.
   */
  userId?: () => string | undefined
  /** The user's server settings changed (`settings` message): refetch them. */
  onSettingsChanged?: (version: number) => void
  /** One of the user's auctions was created or ended (`auction` message, from any tab). */
  onAuctionAnnounced?: (announcement: AuctionAnnouncement) => void
  /** An `auction` or `settings` message about a streamer the user moderates (M4). */
  onModeratedChange?: (change: ModeratedChange) => void
  /** The user's grant from a streamer changed (`access` message, M4). */
  onAccess?: (message: AccessMessage) => void
  /** The team of a followed auction changed (`team` message, M4). */
  onTeam?: (message: TeamMessage) => void
  /** The user's own moderators list changed (`moderators` message, M4). */
  onModeratorsChanged?: (message: ModeratorsMessage) => void
  /** The own wheel list changed or was spun (`wheel` message, from any tab). */
  onWheel?: (message: WheelMessage) => void
  /** An integration's status, listening or counts changed (`integrations` message, M3). */
  onIntegrations?: (version: number) => void
  /** Unsettled redemptions or their statuses changed (`redemptions` message, M3). */
  onRedemptions?: () => void
  /** A socket opened (first connection or a reconnect): refetch what has no seq to resume. */
  onOpen?: () => void
  /** `hello` changed the clock offset: anything scheduled on the server clock re-arms. */
  onClockChange?: () => void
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
  /**
   * Keeps a connection open without following an auction (user messages such as `wheel`, and
   * the clock offset) until the returned function is called.
   */
  hold(): () => void
  /** Current server time (Unix ms), using the offset measured from `hello`. */
  serverNow(): number
  /** Server clock minus client clock (ms); 0 until the first `hello`. */
  clockOffset(): number
  /** Connect now: after re-login (status `unauthorized`), or to skip a backoff wait. */
  reconnect(): void
  /** Close the socket and drop every subscription. */
  close(): void
}

/**
 * Dead-connection detection (M1 review). The server's pings are WebSocket protocol pings, which
 * page JS never sees, so silence alone proves nothing. Instead, after `heartbeatMs` (from
 * `hello`) without any message the client probes: it re-subscribes one followed auction with
 * its `afterSeq`, which the server must answer with an `events` frame (possibly empty; replayed
 * events are skipped as duplicates). No message within `probeTimeoutMs` → the socket is dead:
 * close it and resume with `afterSeq`. A tab hidden longer than `hiddenResumeMs` (laptop sleep,
 * mobile background) resumes the same way when it becomes visible again.
 */
export interface LivenessOptions {
  /** Silence before a probe, until `hello` says otherwise (ms). */
  heartbeatMs: number
  /** How long a probe may go unanswered (ms). */
  probeTimeoutMs: number
  /** How often the watchdog looks (ms). */
  checkEveryMs: number
  /** A tab hidden at least this long reconnects when shown again (ms). */
  hiddenResumeMs: number
}

export const defaultLiveness: LivenessOptions = {
  heartbeatMs: 30_000,
  probeTimeoutMs: 10_000,
  checkEveryMs: 5_000,
  hiddenResumeMs: 60_000,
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

/** How long the default session check may take before it counts as a network failure (ms). */
export const sessionCheckTimeoutMs = { value: 10_000 }

async function defaultCheckSession(): Promise<boolean> {
  // A hanging request must not stall reconnecting: give up (and retry with backoff) after a while.
  const controller = new AbortController()
  const timer = setTimeout(
    () => controller.abort(new DOMException('session check timed out', 'TimeoutError')),
    sessionCheckTimeoutMs.value,
  )
  try {
    await api.get('/api/v1/me', { signal: controller.signal })
    return true
  } catch (error) {
    return !isUnauthorized(error)
  } finally {
    clearTimeout(timer)
  }
}

/** The browser says there is no network: dialing would only fail. */
function offline(): boolean {
  return typeof navigator !== 'undefined' && navigator.onLine === false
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

function parseMessage(data: unknown): LiveServerMessage | undefined {
  if (typeof data !== 'string') return undefined
  try {
    const parsed = JSON.parse(data) as unknown
    if (
      typeof parsed === 'object' &&
      parsed !== null &&
      typeof (parsed as LiveServerMessage).type === 'string'
    )
      return parsed as LiveServerMessage
  } catch {
    /* ignore malformed frames */
  }
  return undefined
}

interface Subscription {
  auctionId: string
  subscriber: AuctionSubscriber
  /** Seq of the last delivered snapshot or event; undefined while waiting for a snapshot. */
  lastSeq: number | undefined
  /** The socket the subscribe message went out on, if any. */
  sentOn: WebSocketLike | undefined
  /** When this subscription last re-subscribed for a snapshot after a gap (client clock). */
  lastResyncAt: number
  /** A resync held back by the one-per-second floor. */
  resyncTimer: ReturnType<typeof setTimeout> | undefined
}

/** Fewest milliseconds between two gap resyncs of one subscription (server allows ~1/s). */
const minResyncMs = 1000

export function createRealtimeClient(options: RealtimeClientOptions = {}): RealtimeClient {
  const backoff = { ...defaultBackoff, ...options.backoff }
  const idleCloseMs = options.idleCloseMs ?? 5_000
  const liveness = { ...defaultLiveness, ...options.liveness }
  const random = options.random ?? Math.random
  const now = options.now ?? (() => Date.now())
  const createSocket = options.createSocket ?? ((url: string) => new WebSocket(url))
  const checkSession = options.checkSession ?? defaultCheckSession
  const report = options.reportError ?? defaultReportError
  const resolveUrl = () =>
    typeof options.url === 'function' ? options.url() : (options.url ?? defaultUrl())

  const status = shallowRef<ConnectionStatus>('idle')
  const subs = new Map<string, Subscription>()
  /**
   * Holders that want the connection without a subscription (`hold()`). A set of tokens rather
   * than a count (M3 review H5): `close()` clears it, and a release after that finds its token
   * gone and does nothing, so a later `hold()` still connects.
   */
  const holds = new Set<symbol>()
  /** Something wants a connection: a subscription or a hold. */
  const wanted = () => subs.size > 0 || holds.size > 0

  let socket: WebSocketLike | undefined
  let socketOpen = false
  let openedAt = 0
  let attempt = 0
  let offset = 0
  let unauthorized = false
  /** Silence before a liveness probe (ms); `hello` sets it from the server's ping interval. */
  let heartbeatMs = liveness.heartbeatMs
  let lastMessageAt = 0
  /** When the pending probe times out (0 = no probe out). */
  let probeDeadline = 0
  /** A `ping` probe is out on a held socket; its `bad_request` answer is not an error. */
  let pingOut = false
  let watchdogTimer: ReturnType<typeof setInterval> | undefined
  /** When the tab was hidden (0 = visible). */
  let hiddenAt = 0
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

  /** The socket is gone: nothing is subscribed on it any more. */
  function forgetSocketSubscriptions(): void {
    for (const sub of subs.values()) sub.sentOn = undefined
  }

  function clearReconnect(): void {
    if (reconnectTimer !== undefined) clearTimeout(reconnectTimer)
    reconnectTimer = undefined
  }

  /**
   * Listens for `online`/`offline` and tab visibility while the client has (or is getting) a
   * connection.
   */
  function watchNetwork(): void {
    window.addEventListener('online', onOnline)
    window.addEventListener('offline', onOffline)
    document.addEventListener('visibilitychange', onVisibility)
  }

  function unwatchNetwork(): void {
    window.removeEventListener('online', onOnline)
    window.removeEventListener('offline', onOffline)
    document.removeEventListener('visibilitychange', onVisibility)
    hiddenAt = 0
  }

  function startWatchdog(): void {
    stopWatchdog()
    lastMessageAt = now()
    watchdogTimer = setInterval(checkLiveness, liveness.checkEveryMs)
  }

  function stopWatchdog(): void {
    if (watchdogTimer !== undefined) clearInterval(watchdogTimer)
    watchdogTimer = undefined
    probeDeadline = 0
    pingOut = false
  }

  /**
   * Re-subscribes one followed auction with a baseline; its answer proves the socket alive.
   * A socket only held (own wheel list, settings, redemptions: no subscription) sends a `ping`
   * instead (M3 review L25). Today's server answers any unknown message type with
   * `error{bad_request}` without closing (m1-design §6.1 lists an app-level `ping`/`pong` as a
   * follow-up; a `pong` will work unchanged, as any frame proves the socket alive).
   */
  function probe(): boolean {
    for (const sub of subs.values()) {
      if (sub.lastSeq === undefined || sub.sentOn !== socket) continue
      sendSubscribe(sub)
      return true
    }
    if (subs.size > 0 || holds.size === 0 || !socket || !socketOpen) return false
    socket.send(JSON.stringify({ type: 'ping' }))
    pingOut = true
    return true
  }

  function checkLiveness(): void {
    if (!socket || !socketOpen) return
    const t = now()
    if (probeDeadline > 0) {
      if (t >= probeDeadline) dropDeadSocket()
      return
    }
    if (t - lastMessageAt >= heartbeatMs && probe()) probeDeadline = t + liveness.probeTimeoutMs
  }

  /**
   * The socket is (probably) dead without a close event: replace it and resume every
   * subscription with afterSeq.
   */
  function dropDeadSocket(): void {
    closeSocket()
    if (!wanted()) {
      clearIdle()
      unwatchNetwork()
      status.value = 'idle'
      return
    }
    scheduleBackoff()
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
    // A socket that was fine for a while does not count towards the backoff (as in handleClose).
    if (ws && socketOpen && now() - openedAt >= backoff.stableMs) attempt = 0
    socket = undefined
    socketOpen = false
    stopWatchdog()
    forgetSocketSubscriptions()
    if (!ws) return
    detach(ws)
    try {
      ws.close(1000)
    } catch {
      /* already closed */
    }
  }

  /**
   * Offline: a socket that lives through it may be half-open and never fire `close` (M20), so
   * drop it now; the reconnect waits for `online` or the backoff, and resumes with afterSeq.
   */
  function onOffline(): void {
    if (socket) dropDeadSocket()
  }

  /**
   * Back online: connect now, skipping a backoff wait, a session check still out, or a dial
   * held back while offline. The network changed, so the backoff starts over.
   */
  function onOnline(): void {
    if (unauthorized || socket || !wanted()) return
    attempt = 0
    clearReconnect()
    connect()
  }

  /** Shown again after a long time hidden (sleep, background): reconnect and resume. */
  function onVisibility(): void {
    if (document.visibilityState === 'hidden') {
      hiddenAt = now()
      return
    }
    const hiddenFor = hiddenAt > 0 ? now() - hiddenAt : 0
    hiddenAt = 0
    if (unauthorized || hiddenFor < liveness.hiddenResumeMs) return
    if (!socket) {
      // Waiting (backoff, a session check, offline): try now instead.
      if (reconnectTimer !== undefined || wanted()) {
        clearReconnect()
        connect()
      }
      return
    }
    closeSocket()
    if (!wanted()) {
      clearIdle()
      unwatchNetwork()
      status.value = 'idle'
      return
    }
    status.value = 'reconnecting'
    connect()
  }

  function scheduleReconnect(delay: number): void {
    clearReconnect()
    status.value = 'reconnecting'
    reconnectTimer = setTimeout(() => {
      reconnectTimer = undefined
      connect()
    }, delay)
  }

  function scheduleBackoff(): void {
    scheduleReconnect(backoffDelay(attempt, random, backoff))
    attempt += 1
  }

  function connect(): void {
    clearReconnect()
    if (socket || unauthorized) return
    if (!wanted()) {
      status.value = 'idle'
      return
    }
    // A session check still running for an earlier socket no longer matters.
    generation += 1
    watchNetwork()
    if (offline()) {
      // No network: do not dial; `online` (watched above) connects.
      status.value = 'reconnecting'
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
      startWatchdog()
      for (const sub of subs.values()) sendSubscribe(sub)
      if (options.onOpen) safely(options.onOpen)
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
    unwatchNetwork()
    unauthorized = true
    status.value = 'unauthorized'
    if (options.onUnauthorized) safely(options.onUnauthorized)
  }

  function goForbidden(): void {
    clearReconnect()
    unwatchNetwork()
    const dropped = [...subs.values()]
    for (const sub of dropped) dropSubscription(sub)
    subs.clear()
    status.value = 'forbidden'
    for (const sub of dropped)
      if (sub.subscriber.onForbidden) safely(() => sub.subscriber.onForbidden?.())
    if (options.onForbidden) safely(options.onForbidden)
  }

  function handleClose(code: number, reason: string): void {
    // The socket is gone, so a pending idle close has nothing left to do (and must not
    // overwrite 'unauthorized' or 'forbidden' with 'idle' later).
    clearIdle()
    const wasOpen = socketOpen
    const ws = socket
    socket = undefined
    socketOpen = false
    stopWatchdog()
    if (ws) detach(ws)
    forgetSocketSubscriptions()
    if (wasOpen && now() - openedAt >= backoff.stableMs) attempt = 0

    if (code === CloseUnauthorized) return goUnauthorized()
    if (code === CloseForbidden) return goForbidden()
    if (!wanted()) {
      unwatchNetwork()
      status.value = 'idle'
      return
    }

    switch (code) {
      case CloseServiceRestart: {
        const hinted = parseReconnectIn(reason)
        // Never wait longer than the backoff cap (a huge hint would also overflow setTimeout).
        if (hinted === undefined) scheduleBackoff()
        else scheduleReconnect(Math.min(hinted, backoff.maxMs))
        return
      }
      case CloseResync:
        // Too slow: reconnect and resume with afterSeq; the server picks replay or snapshot.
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
    if (current !== generation || socket || unauthorized || !wanted()) return
    if (alive) scheduleBackoff()
    else goUnauthorized()
  }

  /**
   * The streamer an `auction` or `settings` message is about when that is not the signed-in
   * user (M4, R7); undefined for the user's own message (no `streamerId`, the own id, or no id
   * known yet).
   */
  function moderatedStreamer(message: LiveServerMessage): string | undefined {
    const streamerId = message.streamerId
    if (typeof streamerId !== 'string' || !streamerId) return undefined
    const own = options.userId?.()
    if (!own || own === streamerId) return undefined
    return streamerId
  }

  function handleMessage(data: unknown): void {
    const message = parseMessage(data)
    if (!message) return
    // Any frame proves the socket alive.
    lastMessageAt = now()
    probeDeadline = 0
    const pinged = pingOut
    pingOut = false
    const sub = message.auctionId ? subs.get(message.auctionId) : undefined
    switch (message.type) {
      case MsgHello:
        if (typeof message.serverTime === 'number') {
          const next = message.serverTime - now()
          const changed = next !== offset
          offset = next
          if (changed && options.onClockChange) safely(options.onClockChange)
        }
        if (typeof message.heartbeatMs === 'number' && message.heartbeatMs > 0)
          heartbeatMs = message.heartbeatMs
        return
      case MsgSnapshot: {
        const state = message.state
        if (!sub || !state || typeof state !== 'object') return
        const seq = typeof message.seq === 'number' ? message.seq : state.seq
        sub.lastSeq = seq
        safely(() => sub.subscriber.onSnapshot(state, seq))
        return
      }
      case MsgEvents:
        if (sub && Array.isArray(message.events)) deliver(sub, message.events)
        return
      case MsgAuction: {
        if (!message.auctionId || !message.status) return
        const { auctionId, status } = message
        const streamerId = moderatedStreamer(message)
        if (streamerId !== undefined) {
          const change: ModeratedChange = { streamerId, type: 'auction', auctionId, status }
          if (options.onModeratedChange) safely(() => options.onModeratedChange?.(change))
        } else if (options.onAuctionAnnounced) {
          safely(() => options.onAuctionAnnounced?.({ auctionId, status }))
        }
        return
      }
      case MsgSettings: {
        if (typeof message.version !== 'number') return
        const version = message.version
        const streamerId = moderatedStreamer(message)
        if (streamerId !== undefined) {
          const change: ModeratedChange = { streamerId, type: 'settings', version }
          if (options.onModeratedChange) safely(() => options.onModeratedChange?.(change))
        } else if (options.onSettingsChanged) {
          safely(() => options.onSettingsChanged?.(version))
        }
        return
      }
      case MsgAccess: {
        if (typeof message.streamerId !== 'string' || !message.streamerId) return
        if (typeof message.role !== 'string' || !options.onAccess) return
        const access: AccessMessage = {
          streamerId: message.streamerId,
          role: message.role,
          permissions: Array.isArray(message.permissions) ? message.permissions : [],
        }
        if (typeof message.preset === 'string' && message.preset) access.preset = message.preset
        safely(() => options.onAccess?.(access))
        return
      }
      case MsgModerators: {
        if (typeof message.streamerId !== 'string' || !message.streamerId) return
        if (!options.onModeratorsChanged) return
        const moderators: ModeratorsMessage = { streamerId: message.streamerId }
        safely(() => options.onModeratorsChanged?.(moderators))
        return
      }
      case MsgTeam: {
        if (!message.auctionId || !Array.isArray(message.team) || !options.onTeam) return
        const team: TeamMessage = { auctionId: message.auctionId, team: message.team }
        safely(() => options.onTeam?.(team))
        return
      }
      case MsgWheel:
        if (typeof message.version === 'number' && options.onWheel) {
          const wheel: WheelMessage = { version: message.version }
          if (message.spin && typeof message.spin === 'object') wheel.spin = message.spin
          if (message.game && typeof message.game === 'object') wheel.game = message.game
          safely(() => options.onWheel?.(wheel))
        }
        return
      case MsgIntegrations:
        if (options.onIntegrations) {
          const version = typeof message.version === 'number' ? message.version : 0
          safely(() => options.onIntegrations?.(version))
        }
        return
      case MsgRedemptions:
        if (options.onRedemptions) safely(() => options.onRedemptions?.())
        return
      case MsgError: {
        // The answer to a held socket's `ping` probe (see probe()).
        if (pinged && !message.auctionId && message.code === ErrCodeBadRequest) return
        const error = { code: message.code ?? 'unknown', message: message.message ?? '' }
        if (sub) {
          // M4 (m4-design §6.2): the subscribe was refused, or access was revoked. The server
          // forgot the subscription; resending it on a reconnect would only be refused again.
          if (error.code === ErrCodeForbidden) {
            dropSubscription(sub)
            subs.delete(sub.auctionId)
          }
          if (sub.subscriber.onError) safely(() => sub.subscriber.onError?.(error))
          if (error.code === ErrCodeForbidden) releaseIfUnwanted()
        } else if (options.onError) {
          safely(() => options.onError?.(error))
        }
        return
      }
    }
  }

  function deliver(sub: Subscription, events: LiveEvent[]): void {
    // No baseline yet (a snapshot is on its way): nothing can be applied.
    if (sub.lastSeq === undefined) return
    const batch: LiveEvent[] = []
    let last = sub.lastSeq
    let gap = false
    for (const event of events) {
      if (typeof event?.seq !== 'number') continue
      if (event.seq <= last) continue
      if (event.seq !== last + 1) {
        gap = true
        break
      }
      batch.push(event)
      last = event.seq
    }
    sub.lastSeq = last
    if (batch.length > 0) safely(() => sub.subscriber.onEvents(batch))
    if (gap) resync(sub)
  }

  /**
   * Lost events: re-subscribe without afterSeq so the server sends a snapshot. At most once a
   * second per subscription (a server that keeps sending gaps must not make us loop); events
   * meanwhile are dropped, as there is no baseline.
   */
  function resync(sub: Subscription): void {
    if (subs.get(sub.auctionId) !== sub) return
    sub.lastSeq = undefined
    if (sub.resyncTimer !== undefined) return
    const wait = sub.lastResyncAt + minResyncMs - now()
    if (wait > 0) {
      sub.resyncTimer = setTimeout(() => {
        sub.resyncTimer = undefined
        if (subs.get(sub.auctionId) === sub && sub.lastSeq === undefined) resync(sub)
      }, wait)
      return
    }
    if (!socket || !socketOpen) return
    sub.lastResyncAt = now()
    if (sub.sentOn === socket) send({ type: MsgUnsubscribe, auctionId: sub.auctionId })
    sendSubscribe(sub)
  }

  function dropSubscription(sub: Subscription): void {
    if (sub.resyncTimer !== undefined) clearTimeout(sub.resyncTimer)
    sub.resyncTimer = undefined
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
      lastSeq: subscribeOptions.afterSeq || undefined,
      sentOn: undefined,
      lastResyncAt: -Infinity,
      resyncTimer: undefined,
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
      dropSubscription(sub)
      subs.delete(auctionId)
      if (socket && sub.sentOn === socket) send({ type: MsgUnsubscribe, auctionId })
      releaseIfUnwanted()
    }
  }

  /** Nothing wants the connection any more: close it after `idleCloseMs`. */
  function releaseIfUnwanted(): void {
    if (wanted()) return
    clearReconnect()
    if (socket) {
      clearIdle()
      idleTimer = setTimeout(() => {
        idleTimer = undefined
        if (wanted()) return
        closeSocket()
        unwatchNetwork()
        status.value = 'idle'
      }, idleCloseMs)
      return
    }
    // No socket: waiting for a backoff timer or a session check. Neither matters any more.
    generation += 1
    unwatchNetwork()
    if (!unauthorized) status.value = 'idle'
  }

  function hold(): () => void {
    const token = Symbol('hold')
    holds.add(token)
    if (socketOpen) clearIdle()
    else ensureConnected()
    return () => {
      // Released already, or close() dropped every hold since: nothing to give back.
      if (!holds.delete(token)) return
      releaseIfUnwanted()
    }
  }

  function reconnect(): void {
    generation += 1
    unauthorized = false
    attempt = 0
    if (socket) return
    clearReconnect()
    if (!wanted()) {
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
    for (const sub of subs.values()) dropSubscription(sub)
    subs.clear()
    holds.clear()
    closeSocket()
    unwatchNetwork()
    unauthorized = false
    attempt = 0
    status.value = 'idle'
  }

  return {
    status: readonly(status),
    subscribe,
    hold,
    serverNow: () => now() + offset,
    clockOffset: () => offset,
    reconnect,
    close,
  }
}

let shared: RealtimeClient | undefined

/** Calls every listener; one that throws is reported and does not stop the others. */
function notify<A extends unknown[]>(listeners: Set<(...args: A) => void>, ...args: A): void {
  for (const listener of listeners) {
    try {
      listener(...args)
    } catch (error) {
      defaultReportError(error)
    }
  }
}
const settingsListeners = new Set<(version: number) => void>()
const auctionListeners = new Set<(announcement: AuctionAnnouncement) => void>()
const unauthorizedListeners = new Set<() => void>()
const wheelListeners = new Set<(message: WheelMessage) => void>()
const openListeners = new Set<() => void>()
const integrationsListeners = new Set<(version: number) => void>()
const redemptionsListeners = new Set<() => void>()
const clockListeners = new Set<() => void>()
const accessListeners = new Set<(message: AccessMessage) => void>()
const teamListeners = new Set<(message: TeamMessage) => void>()
const moderatorsListeners = new Set<(message: ModeratorsMessage) => void>()
const moderatedListeners = new Set<(change: ModeratedChange) => void>()
/** The signed-in user (the auth store keeps it current); see `RealtimeClientOptions.userId`. */
let signedInUserId: string | undefined

/** The tab's realtime client (created on first use; it connects only when something subscribes). */
export function getRealtimeClient(): RealtimeClient {
  shared ??= createRealtimeClient({
    userId: realtimeUserId,
    onUnauthorized: () => notify(unauthorizedListeners),
    onSettingsChanged: emitSettingsChanged,
    onAuctionAnnounced: emitAuctionAnnouncement,
    onModeratedChange: emitModeratedChange,
    onAccess: emitAccess,
    onTeam: emitTeam,
    onModeratorsChanged: emitModeratorsChanged,
    onWheel: emitWheelMessage,
    onIntegrations: emitIntegrations,
    onRedemptions: emitRedemptions,
    onOpen: emitRealtimeOpen,
    onClockChange: emitServerClockChange,
  })
  return shared
}

/** The tab's realtime client if something already created it (so closing it creates nothing). */
export function peekRealtimeClient(): RealtimeClient | undefined {
  return shared
}

/**
 * Runs `listener` whenever the tab's client finds the session ended (4401, or a 401 behind a
 * failed upgrade). Returns a function that removes it.
 */
export function onRealtimeUnauthorized(listener: () => void): () => void {
  unauthorizedListeners.add(listener)
  return () => unauthorizedListeners.delete(listener)
}

/** Replaces the tab's client (tests, the dev fake). Pass undefined to go back to the default. */
export function setRealtimeClient(client: RealtimeClient | undefined): void {
  shared = client
}

/** Passes a `settings` user message to every listener (the shared client calls this). */
export function emitSettingsChanged(version: number): void {
  notify(settingsListeners, version)
}

/**
 * Calls `listener` when the server says the user's settings changed (any subscribed tab).
 * Returns the function that removes it.
 */
export function onSettingsChanged(listener: (version: number) => void): () => void {
  settingsListeners.add(listener)
  return () => settingsListeners.delete(listener)
}

/** Passes an `auction` user message to every listener (the shared client calls this). */
export function emitAuctionAnnouncement(announcement: AuctionAnnouncement): void {
  notify(auctionListeners, announcement)
}

/**
 * Calls `listener` when one of the user's auctions is created or ended (any tab or browser).
 * Returns the function that removes it.
 */
export function onAuctionAnnounced(
  listener: (announcement: AuctionAnnouncement) => void,
): () => void {
  auctionListeners.add(listener)
  return () => auctionListeners.delete(listener)
}

/** Passes a `wheel` user message to every listener (the shared client calls this). */
export function emitWheelMessage(message: WheelMessage): void {
  notify(wheelListeners, message)
}

/**
 * Calls `listener` on every `wheel` user message: the own wheel list changed (`version`) or was
 * spun (`spin`), in any tab. Returns the function that removes it.
 */
export function onWheelMessage(listener: (message: WheelMessage) => void): () => void {
  wheelListeners.add(listener)
  return () => wheelListeners.delete(listener)
}

/** Tells every listener that the tab's socket opened (the shared client calls this). */
export function emitRealtimeOpen(): void {
  notify(openListeners)
}

/**
 * Calls `listener` whenever the tab's socket opens (the first time and after every reconnect),
 * so state without a seq to resume (the own wheel list) can be refetched.
 */
export function onRealtimeOpen(listener: () => void): () => void {
  openListeners.add(listener)
  return () => openListeners.delete(listener)
}

/** Tells every listener that the server clock offset changed (the shared client calls this). */
export function emitServerClockChange(): void {
  notify(clockListeners)
}

/**
 * Calls `listener` when a `hello` changes the server clock offset (the first `hello` of a tab,
 * or a reconnect to a server whose clock differs). Returns the function that removes it.
 */
export function onServerClockChange(listener: () => void): () => void {
  clockListeners.add(listener)
  return () => clockListeners.delete(listener)
}

/** Passes an `integrations` user message to every listener (the shared client calls this). */
export function emitIntegrations(version: number): void {
  notify(integrationsListeners, version)
}

/**
 * Calls `listener` when an integration's status, listening switch or counts changed (any tab,
 * or the server's own workers). `version` is the integration's new version (0 if not sent).
 * Returns the function that removes it.
 */
export function onIntegrations(listener: (version: number) => void): () => void {
  integrationsListeners.add(listener)
  return () => integrationsListeners.delete(listener)
}

/** Passes a `redemptions` user message to every listener (the shared client calls this). */
export function emitRedemptions(): void {
  notify(redemptionsListeners)
}

/**
 * Calls `listener` when unsettled redemptions or their statuses changed: open lists and settle
 * previews refetch. Returns the function that removes it.
 */
export function onRedemptions(listener: () => void): () => void {
  redemptionsListeners.add(listener)
  return () => redemptionsListeners.delete(listener)
}

/**
 * Tells the tab's client who is signed in (the auth store calls this whenever `me` changes), so
 * an `auction` or `settings` message about a moderated streamer is not taken for the own.
 */
export function setRealtimeUserId(id: string | undefined): void {
  signedInUserId = id || undefined
}

/** The signed-in user's id as last set by `setRealtimeUserId`. */
export function realtimeUserId(): string | undefined {
  return signedInUserId
}

/** Passes an `access` user message to every listener (the shared client calls this). */
export function emitAccess(message: AccessMessage): void {
  notify(accessListeners, message)
}

/**
 * Calls `listener` when the user's grant from a streamer changes (M4): new permissions, or
 * `role: "none"` when it ended. Returns the function that removes it.
 */
export function onAccess(listener: (message: AccessMessage) => void): () => void {
  accessListeners.add(listener)
  return () => accessListeners.delete(listener)
}

/** Passes a `team` message to every listener (the shared client calls this). */
export function emitTeam(message: TeamMessage): void {
  notify(teamListeners, message)
}

/**
 * Calls `listener` when the team of a followed auction changes (M4); the message names the
 * auction. Returns the function that removes it.
 */
export function onTeam(listener: (message: TeamMessage) => void): () => void {
  teamListeners.add(listener)
  return () => teamListeners.delete(listener)
}

/** Passes a `moderators` user message to every listener (the shared client calls this). */
export function emitModeratorsChanged(message: ModeratorsMessage): void {
  notify(moderatorsListeners, message)
}

/**
 * Calls `listener` when the signed-in streamer's moderators list changed (M4): refetch it.
 * The socket must be open for it (`hold()`). Returns the function that removes it.
 */
export function onModeratorsChanged(listener: (message: ModeratorsMessage) => void): () => void {
  moderatorsListeners.add(listener)
  return () => moderatorsListeners.delete(listener)
}

/** Passes on a moderated streamer's `auction` or `settings` message (the shared client calls this). */
export function emitModeratedChange(change: ModeratedChange): void {
  notify(moderatedListeners, change)
}

/**
 * Calls `listener` on an `auction` or `settings` message about a streamer the user moderates
 * (M4). Such messages never reach `onAuctionAnnounced` or `onSettingsChanged`. Returns the
 * function that removes it.
 */
export function onModeratedChange(listener: (change: ModeratedChange) => void): () => void {
  moderatedListeners.add(listener)
  return () => moderatedListeners.delete(listener)
}
