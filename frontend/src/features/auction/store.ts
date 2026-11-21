/**
 * The live auction of this tab (M1 design §7.2). State only changes from WebSocket frames
 * (snapshot / events); commands go over REST and never touch the state directly (R5).
 * The state lives in a shallowRef: a 10,000-bid auction must not become deep reactive proxies.
 */
import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { api, ApiError } from '@/shared/api/http'
import { getRealtimeClient, type ConnectionStatus, type RealtimeError } from '@/shared/api/ws'
import type {
  AuctionState,
  AuctionSummary,
  CommandPayloads,
  CommandResult,
  CommandType,
  CreateAuctionRequest,
  CurrentAuction,
  LiveEvent,
  Lot,
} from '@/shared/api/contract'
import { OpsGapError, applyOps, fromState, type LiveAuction } from './ops'
import { sendCommand, type SendOptions } from './commands'
import * as derive from './derive'

export type AuctionPhase = 'idle' | 'loading' | 'none' | 'live' | 'ended' | 'error'

/** Subscription errors worth retrying (the server was draining or busy). */
const transientCodes = new Set(['unavailable', 'busy', 'rate_limited'])
export const resubscribeDelayMs = { value: 1500 }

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

export const useAuctionStore = defineStore('auction', () => {
  const current = shallowRef<AuctionSummary | null>(null)
  const phase = ref<AuctionPhase>('idle')
  const live = shallowRef<LiveAuction | null>(null)
  /** Why loading or following failed (phase `error`): an ApiError or a realtime error. */
  const failure = shallowRef<ApiError | RealtimeError | null>(null)
  const connection = computed<ConnectionStatus>(() => getRealtimeClient().status.value)

  let stopFollowing: (() => void) | null = null
  let retryTimer: ReturnType<typeof setTimeout> | undefined
  /** Bumped on every follow/leave so late callbacks of an old subscription are ignored. */
  let generation = 0

  // ── getters ──
  const orderedLots = computed<Lot[]>(() => (live.value ? derive.orderedLots(live.value) : []))
  const totalAmount = computed(() => derive.totalAmount(orderedLots.value))
  const sumEffective = computed(() => derive.sumEffective(orderedLots.value))
  const leaderId = computed(() => derive.leaderOf(orderedLots.value))
  const bidCount = computed(() => (live.value ? derive.bidCount(live.value) : 0))
  const lotCount = computed(() => live.value?.lotOrder.length ?? 0)
  const pending = computed(() => live.value?.pending ?? [])
  const isLive = computed(() => phase.value === 'live')

  function chance(lotId: string): number | null {
    const lot = live.value?.lots[lotId]
    return lot ? derive.chanceOf(lot, sumEffective.value) : null
  }

  function contributors(lotId: string): derive.Contributor[] {
    const lot = live.value?.lots[lotId]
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

  function applyEvents(events: LiveEvent[]): void {
    if (!live.value) return
    try {
      live.value = applyOps(live.value, events)
    } catch (error) {
      if (!(error instanceof OpsGapError)) throw error
      // The client and the socket disagree on the seq: start over from a snapshot.
      resubscribe(false)
      return
    }
    afterChange()
  }

  function afterChange(): void {
    const state = live.value
    if (!state) return
    current.value = summaryOf(state)
    phase.value = state.meta.status === 'ended' ? 'ended' : 'live'
    failure.value = null
  }

  function onRealtimeError(error: RealtimeError): void {
    if (transientCodes.has(error.code)) {
      clearTimeout(retryTimer)
      retryTimer = setTimeout(() => resubscribe(true), resubscribeDelayMs.value)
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
    const afterSeq = resume ? live.value?.seq : undefined
    unsubscribe()
    subscribe(id, afterSeq)
  }

  /** Follows an auction: subscribes and waits for its snapshot. */
  function follow(summary: AuctionSummary): void {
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
    phase.value = 'loading'
    failure.value = null
    try {
      const result = await api.get<CurrentAuction>('/api/v1/auctions/current')
      if (result?.auction) follow(result.auction)
      else {
        unsubscribe()
        current.value = null
        live.value = null
        phase.value = 'none'
      }
    } catch (error) {
      failure.value = error instanceof ApiError ? error : null
      phase.value = 'error'
      throw error
    }
  }

  /** Creates an auction and follows it. Rejects with ApiError (e.g. live_auction_exists). */
  async function create(request: CreateAuctionRequest): Promise<AuctionSummary> {
    const summary = await api.post<AuctionSummary>('/api/v1/auctions', request)
    follow(summary)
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
    unsubscribe()
    current.value = null
    live.value = null
    failure.value = null
    phase.value = 'idle'
  }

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
    pending,
    isLive,
    chance,
    contributors,
    visibleLots,
    sortedPending,
    load,
    create,
    follow,
    send,
    applySnapshot,
    applyEvents,
    leave,
  }
})
