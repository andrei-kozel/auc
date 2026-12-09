/**
 * An in-memory RealtimeClient for tests and the dev fake (M1 design §9.2): records
 * subscriptions and lets the caller push snapshots and events as the server would.
 */
import { readonly, shallowRef } from 'vue'
import type { AuctionState, LiveEvent } from '@/shared/api/contract'
import type {
  AuctionSubscriber,
  ConnectionStatus,
  RealtimeClient,
  RealtimeError,
  SubscribeOptions,
} from '@/shared/api/ws'

export interface FakeRealtimeClient extends RealtimeClient {
  readonly subscriptions: Map<string, { subscriber: AuctionSubscriber; options?: SubscribeOptions }>
  /** Every subscribe call, in order (auction id and afterSeq). */
  readonly log: { auctionId: string; afterSeq?: number }[]
  /** Open holds (`hold()` calls not yet released). */
  readonly holds: number
  setStatus(status: ConnectionStatus): void
  setOffset(ms: number): void
  snapshot(auctionId: string, state: AuctionState): void
  events(auctionId: string, events: LiveEvent[]): void
  error(auctionId: string, error: RealtimeError): void
}

export function createFakeRealtime(now: () => number = () => Date.now()): FakeRealtimeClient {
  const status = shallowRef<ConnectionStatus>('idle')
  const subscriptions: FakeRealtimeClient['subscriptions'] = new Map()
  const log: FakeRealtimeClient['log'] = []
  let offset = 0
  let holds = 0

  return {
    status: readonly(status),
    subscriptions,
    log,
    subscribe(auctionId, subscriber, options) {
      if (subscriptions.has(auctionId)) throw new Error(`fake: already subscribed to ${auctionId}`)
      const entry = { subscriber, options }
      subscriptions.set(auctionId, entry)
      log.push({ auctionId, afterSeq: options?.afterSeq })
      status.value = 'open'
      return () => {
        if (subscriptions.get(auctionId) === entry) subscriptions.delete(auctionId)
      }
    },
    hold() {
      holds += 1
      status.value = 'open'
      let released = false
      return () => {
        if (released) return
        released = true
        holds -= 1
      }
    },
    get holds() {
      return holds
    },
    serverNow: () => now() + offset,
    clockOffset: () => offset,
    reconnect() {},
    close() {
      subscriptions.clear()
      status.value = 'idle'
    },
    setStatus(next) {
      status.value = next
    },
    setOffset(ms) {
      offset = ms
    },
    snapshot(auctionId, state) {
      subscriptions.get(auctionId)?.subscriber.onSnapshot(state, state.seq)
    },
    events(auctionId, events) {
      subscriptions.get(auctionId)?.subscriber.onEvents(events)
    },
    error(auctionId, error) {
      const entry = subscriptions.get(auctionId)
      // As the real client: a forbidden error ends the subscription before the subscriber hears.
      if (error.code === 'forbidden') subscriptions.delete(auctionId)
      entry?.subscriber.onError?.(error)
    },
  }
}
