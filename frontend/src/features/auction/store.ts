/**
 * The live auction of this tab (M1 design §7.2). State only changes from WebSocket frames
 * (snapshot / events); commands go over REST and never touch the state directly (R5).
 * The state lives in a shallowRef: a 10,000-bid auction must not become deep reactive proxies.
 */
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { api, ApiError, isApiError } from '@/shared/api/http'
import { getEarly } from '@/shared/api/early'
import { currentAuctionPath } from '@/shared/api/paths'
import {
  backoffDelay,
  getRealtimeClient,
  onAccess,
  onAuctionAnnounced,
  onTeam,
  type ConnectionStatus,
  type RealtimeError,
} from '@/shared/api/ws'
import {
  AccessRoleModerator,
  AccessRoleNone,
  RoleModerator,
  RoleStreamer,
  type AuctionState,
  type AuctionSummary,
  type Bid,
  type CommandPayloads,
  type CommandResult,
  type CommandType,
  type CreateAuctionRequest,
  type CurrentAuction,
  type LiveEvent,
  type Lot,
  type TeamMember,
  type Viewer,
} from '@/shared/api/contract'
import { ErrCodeForbidden } from '@/shared/api/generated/realtime'
import { OpsGapError, applyOps, fromState, type LiveAuction } from './ops'
import { sendCommand, type SendOptions } from './commands'
import { can } from './capabilities'
import * as derive from './derive'

const noIds: string[] = []
const noBids: Bid[] = []
const noTeam: TeamMember[] = []

/**
 * Called after a batch of live events has been applied, with the state before it (M4-07: the
 * badges read who changed what). Not called for snapshots or a batch that failed to apply.
 */
export type LiveEventsListener = (events: LiveEvent[], before: LiveAuction) => void

/**
 * `forbidden` (M4): the user lost access to the followed auction (the subscription was refused
 * or revoked, or an `access` message ended the grant). Not retried; `live` is cleared.
 */
export type AuctionPhase = 'idle' | 'loading' | 'none' | 'live' | 'ended' | 'error' | 'forbidden'

/** Subscription errors worth retrying (the server was draining or busy). */
const transientCodes = new Set(['unavailable', 'busy', 'rate_limited'])
/** Minimum wait before re-subscribing after a transient error (backoff with jitter is added). */
export const resubscribeDelayMs = { value: 1000 }

const minResubscribeMs = 1000

function reportError(error: unknown): void {
  if (typeof globalThis.reportError === 'function') globalThis.reportError(error)
  else console.error(error)
}

function summaryOf(state: LiveAuction): AuctionSummary {
  const { meta } = state
  const summary: AuctionSummary = {
    id: meta.id,
    name: meta.name,
    type: meta.type,
    typeLabel: meta.typeLabel,
    status: meta.status,
    createdAt: meta.createdAt,
  }
  if (meta.endedAt) summary.endedAt = meta.endedAt
  if (meta.winner) summary.winner = meta.winner
  return summary
}

function summaryOfState(state: AuctionState): AuctionSummary {
  const { auction } = state
  const summary: AuctionSummary = {
    id: auction.id,
    name: auction.name,
    type: auction.type,
    typeLabel: auction.typeLabel,
    status: auction.status,
    createdAt: auction.createdAt,
  }
  if (auction.endedAt) summary.endedAt = auction.endedAt
  if (auction.winner) summary.winner = auction.winner
  return summary
}

export const useAuctionStore = defineStore('auction', () => {
  const current = shallowRef<AuctionSummary | null>(null)
  const phase = ref<AuctionPhase>('idle')
  const live = shallowRef<LiveAuction | null>(null)
  /** Why loading or following failed (phase `error`): an ApiError or a realtime error. */
  const failure = shallowRef<ApiError | RealtimeError | null>(null)
  const connection = computed<ConnectionStatus>(() => getRealtimeClient().status.value)

  let stopFollowing: (() => void) | null = null
  let retryTimer: ReturnType<typeof setTimeout> | undefined
  let retryAttempt = 0
  let lastResubscribeAt = 0
  let loadGeneration = 0
  /** Bumped by leave(): a create() answering after the user left must not subscribe. */
  let leaves = 0
  /** Bumped on every follow/leave so late callbacks of an old subscription are ignored. */
  let generation = 0
  /**
   * Whose auction this tab follows: the user's own (`load`, `create`), or one picked by id
   * (`loadFor`: a streamer the user moderates, M4-08). Only the own board follows the user's
   * own `auction` announcements.
   */
  let target: 'own' | 'byId' = 'own'

  // ── getters ──
  // Each getter depends on the narrowest stable piece of `live`: applyOps keeps unchanged
  // containers by identity, so an unrelated op (a timer tick) leaves these values identical and
  // no lot row or bid card re-renders (M1 review, render isolation).
  const lotsById = computed<Record<string, Lot> | undefined>(() => live.value?.lots)
  const lotOrder = computed<string[]>(() => live.value?.lotOrder ?? noIds)
  const pending = computed<Bid[]>(() => live.value?.pending ?? noBids)
  const orderedLots = computed<Lot[]>(() => {
    const lots = lotsById.value
    return lots ? lotOrder.value.map((id) => lots[id]).filter((lot): lot is Lot => !!lot) : []
  })
  const totalAmount = computed(() => derive.totalAmount(orderedLots.value))
  const sumEffective = computed(() => derive.sumEffective(orderedLots.value))
  const leaderId = computed(() => derive.leaderOf(orderedLots.value))
  const bidCount = computed(
    () => pending.value.length + orderedLots.value.reduce((n, lot) => n + lot.bids.length, 0),
  )
  const lotCount = computed(() => lotOrder.value.length)
  /** Lots by trimmed, lower-cased name, for the bid cards' "To {lot}" (first lot wins). */
  const lotByName = computed(() => {
    const map = new Map<string, Lot>()
    for (const lot of orderedLots.value) {
      const key = derive.nameKey(lot.name)
      if (!map.has(key)) map.set(key, lot)
    }
    return map
  })
  const isLive = computed(() => phase.value === 'live')
  /** The auction's meta (changes only on auction ops). */
  const meta = computed(() => live.value?.meta)
  /** The latest spin of the auction wheel (M2; changes only on `spin` ops and snapshots). */
  const spin = computed(() => live.value?.spin ?? null)
  /** The wheel game after its latest round, the next seal, and the lots off the wheel (M7). */
  const game = computed(() => live.value?.game ?? null)
  const seal = computed(() => live.value?.seal ?? null)
  const wheelOut = computed<string[]>(() => live.value?.wheelOut ?? noIds)
  /** The auction timer (changes only on timer ops). */
  const timer = computed(() => live.value?.timer)
  /**
   * What this user may do (M4-03); undefined = the streamer (Grants off, or no auction). Read it
   * through `capabilities.ts`.
   */
  const viewer = computed<Viewer | undefined>(() => live.value?.viewer)
  /** The streamer and the active moderators (M4); empty when the server sends none. */
  const team = computed<TeamMember[]>(() => live.value?.team ?? noTeam)
  /** The user id of the followed auction's streamer, when the team names one. */
  const streamerId = computed(() => team.value.find((m) => m.role === RoleStreamer)?.userId)
  /**
   * May this user refund channel points (the Refunds permission, m3-design §2.2)? The streamer
   * always may; a moderator per grant (M4).
   */
  const canRefund = computed(() => can(viewer.value, 'refunds'))

  function lotById(lotId: string): Lot | undefined {
    return lotsById.value?.[lotId]
  }

  function chance(lotId: string): number | null {
    const lot = lotsById.value?.[lotId]
    return lot ? derive.chanceOf(lot, sumEffective.value) : null
  }

  function contributors(lotId: string): derive.Contributor[] {
    const lot = lotsById.value?.[lotId]
    return lot ? derive.contributorsOf(lot) : []
  }

  function visibleLots(options: derive.VisibleLotsOptions): Lot[] {
    return derive.visibleLots(orderedLots.value, options)
  }

  function sortedPending(sort: string) {
    return derive.sortedPending(pending.value, sort)
  }

  // ── realtime ──
  function applySnapshot(state: AuctionState): void {
    live.value = fromState(state)
    afterChange()
  }

  const eventListeners = new Set<LiveEventsListener>()

  /** Follows applied live events (see LiveEventsListener); returns the unsubscribe. */
  function onLiveEvents(listener: LiveEventsListener): () => void {
    eventListeners.add(listener)
    return () => {
      eventListeners.delete(listener)
    }
  }

  function applyEvents(events: LiveEvent[]): void {
    const before = live.value
    if (!before) return
    try {
      live.value = applyOps(before, events)
    } catch (error) {
      // A gap, or ops this client cannot apply: never keep a state that may be wrong. Start over
      // from a fresh snapshot (and report anything that is not a plain gap).
      if (!(error instanceof OpsGapError)) reportError(error)
      resubscribe(false)
      return
    }
    afterChange()
    for (const listener of eventListeners) {
      try {
        listener(events, before)
      } catch (error) {
        reportError(error)
      }
    }
  }

  function afterChange(): void {
    const state = live.value
    if (!state) return
    current.value = summaryOf(state)
    phase.value = state.meta.status === 'ended' ? 'ended' : 'live'
    failure.value = null
    retryAttempt = 0
    // A healthy frame arrived: a retry scheduled for an earlier error would only tear it down.
    clearTimeout(retryTimer)
    retryTimer = undefined
  }

  /**
   * Access to the followed auction is gone (M4, m4-design §6.2): stop following, drop what this
   * user may no longer read, and do not retry.
   */
  function loseAccess(error: RealtimeError): void {
    unsubscribe()
    live.value = null
    current.value = null
    failure.value = error
    phase.value = 'forbidden'
  }

  function onRealtimeError(error: RealtimeError): void {
    if (error.code === ErrCodeForbidden) {
      loseAccess(error)
      return
    }
    if (transientCodes.has(error.code)) {
      clearTimeout(retryTimer)
      // Exponential backoff with full jitter, like the socket's own reconnects.
      const delay = resubscribeDelayMs.value + backoffDelay(retryAttempt)
      retryAttempt += 1
      retryTimer = setTimeout(() => resubscribe(true), delay)
      return
    }
    failure.value = error
    phase.value = 'error'
    unsubscribe()
  }

  function subscribe(auctionId: string, afterSeq?: number): void {
    const mine = ++generation
    const guard =
      <A extends unknown[]>(fn: (...args: A) => void) =>
      (...args: A) => {
        if (mine === generation) fn(...args)
      }
    stopFollowing = getRealtimeClient().subscribe(
      auctionId,
      {
        onSnapshot: guard((state: AuctionState) => applySnapshot(state)),
        onEvents: guard((events: LiveEvent[]) => applyEvents(events)),
        onError: guard((error: RealtimeError) => onRealtimeError(error)),
        onForbidden: guard(() => {
          stopFollowing = null
          failure.value = { code: 'forbidden', message: '' }
          phase.value = 'error'
        }),
      },
      afterSeq ? { afterSeq } : undefined,
    )
  }

  function unsubscribe(): void {
    clearTimeout(retryTimer)
    retryTimer = undefined
    generation += 1
    stopFollowing?.()
    stopFollowing = null
  }

  /** Re-subscribes to the current auction: resuming after its seq, or from a fresh snapshot. */
  function resubscribe(resume: boolean): void {
    const id = current.value?.id
    if (!id) return
    // The server allows about one subscribe per second per socket: never loop faster.
    const wait = lastResubscribeAt + minResubscribeMs - Date.now()
    if (wait > 0) {
      // Starting over from a snapshot: stop applying events to the broken state meanwhile.
      if (!resume) unsubscribe()
      clearTimeout(retryTimer)
      retryTimer = setTimeout(() => resubscribe(resume), wait)
      return
    }
    lastResubscribeAt = Date.now()
    const afterSeq = resume ? live.value?.seq : undefined
    unsubscribe()
    subscribe(id, afterSeq)
  }

  /** Follows an auction: subscribes and waits for its snapshot. */
  function follow(summary: AuctionSummary): void {
    // A load() still in flight must not replace the auction followed now.
    loadGeneration += 1
    unsubscribe()
    current.value = summary
    live.value = null
    failure.value = null
    phase.value = 'loading'
    subscribe(summary.id)
  }

  // ── actions ──
  /** Finds the streamer's live auction (GET /auctions/current) and follows it. */
  async function load(): Promise<void> {
    const mine = ++loadGeneration
    target = 'own'
    phase.value = 'loading'
    failure.value = null
    try {
      const result = await getEarly<CurrentAuction>(currentAuctionPath)
      // The user left (or loaded again) while this request was out: drop its answer.
      if (mine !== loadGeneration) return
      if (result?.auction) follow(result.auction)
      else {
        unsubscribe()
        current.value = null
        live.value = null
        phase.value = 'none'
      }
    } catch (error) {
      if (mine !== loadGeneration) return
      failure.value = error instanceof ApiError ? error : null
      phase.value = 'error'
      throw error
    }
  }

  /**
   * Follows the live auction `auctionId` of a streamer this user moderates (M4-08, m4-design §8):
   * `GET /auctions/{id}` checks access and names the auction, then the snapshot arrives over the
   * socket as for `load()`. A 403 means the grant is gone: phase `forbidden`, not retried.
   * Rejects with ApiError.
   */
  async function loadFor(auctionId: string): Promise<void> {
    const mine = ++loadGeneration
    target = 'byId'
    if (current.value?.id !== auctionId) {
      unsubscribe()
      current.value = null
      live.value = null
    }
    phase.value = 'loading'
    failure.value = null
    try {
      const state = await api.get<AuctionState>(`/api/v1/auctions/${encodeURIComponent(auctionId)}`)
      if (mine !== loadGeneration) return
      follow(summaryOfState(state))
    } catch (error) {
      if (mine !== loadGeneration) return
      unsubscribe()
      current.value = null
      live.value = null
      failure.value = error instanceof ApiError ? error : null
      phase.value = isApiError(error, ErrCodeForbidden) ? 'forbidden' : 'error'
      throw error
    }
  }

  /** Creates an auction and follows it. Rejects with ApiError (e.g. live_auction_exists). */
  async function create(request: CreateAuctionRequest): Promise<AuctionSummary> {
    const left = leaves
    const summary = await api.post<AuctionSummary>('/api/v1/auctions', request)
    // The user left the board meanwhile: do not subscribe. (follow() itself makes a load() still
    // in flight drop its answer; a failed POST leaves any such load alone.)
    if (left === leaves) {
      target = 'own'
      follow(summary)
    }
    return summary
  }

  /** Sends a command to the followed auction. Rejects with ApiError. */
  function send<T extends CommandType>(
    type: T,
    payload: CommandPayloads[T],
    options?: SendOptions,
  ): Promise<CommandResult> {
    const id = current.value?.id
    if (!id) return Promise.reject(new ApiError(0, 'no_auction', 'no auction is open'))
    return sendCommand(id, type, payload, options)
  }

  /** Stops following (leaving the board). */
  function leave(): void {
    target = 'own'
    leaves += 1
    loadGeneration += 1
    retryAttempt = 0
    unsubscribe()
    current.value = null
    live.value = null
    failure.value = null
    phase.value = 'idle'
  }

  // Another tab or browser created or ended an auction (QA BUG-07): a new live auction
  // replaces whatever this tab shows (an ended board, or nothing).
  const stopAnnouncements = onAuctionAnnounced(({ auctionId, status }) => {
    if (status !== 'live' || auctionId === current.value?.id) return
    if (phase.value === 'idle') return // not on the board
    if (target !== 'own') return // a moderated streamer's board: not this user's auction
    void load().catch(() => {})
  })
  // M4: the team of the followed auction changed.
  const stopTeam = onTeam((message) => {
    const state = live.value
    if (!state || state.meta.id !== message.auctionId) return
    live.value = { ...state, team: message.team }
  })
  // M4: the user's grant from the followed auction's streamer changed. On the streamer's own
  // board this never matches (access messages never name the receiving user).
  const stopAccess = onAccess((message) => {
    if (!live.value || !streamerId.value || streamerId.value !== message.streamerId) return
    if (message.role === AccessRoleModerator) {
      const next: Viewer = { role: RoleModerator, permissions: [...message.permissions] }
      live.value = { ...live.value, viewer: next }
    } else if (message.role === AccessRoleNone) {
      loseAccess({ code: ErrCodeForbidden, message: '' })
    }
  })
  onScopeDispose(() => {
    stopAnnouncements()
    stopTeam()
    stopAccess()
    unsubscribe()
  })

  return {
    current,
    phase,
    live,
    failure,
    connection,
    orderedLots,
    totalAmount,
    sumEffective,
    leaderId,
    bidCount,
    lotCount,
    lotByName,
    lotById,
    pending,
    isLive,
    meta,
    spin,
    game,
    seal,
    wheelOut,
    timer,
    viewer,
    team,
    canRefund,
    chance,
    contributors,
    visibleLots,
    sortedPending,
    load,
    loadFor,
    create,
    follow,
    send,
    applySnapshot,
    applyEvents,
    onLiveEvents,
    leave,
  }
})
