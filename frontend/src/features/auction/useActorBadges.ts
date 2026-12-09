/**
 * "Who did what" badges (M4-07, m4-design §8, PD-18): for a few seconds after someone else
 * changes a lot or a bid, its row or card names them. Everyone on the board sees them; never for
 * one's own actions; Twitch shows as "Twitch"; system events (timer expiry, erasure) show none.
 *
 * One instance per Pinia (a small store), so the lot table, the queue and the bids dialog of
 * the board (and the moderator view, M4-08) read the same badges. Reads are per id on reactive
 * Maps: a new badge re-renders only the row or card it names.
 */
import { defineStore } from 'pinia'
import { onScopeDispose, shallowReactive, shallowRef, watch } from 'vue'
import { useAuthStore } from '@/features/auth/store'
import {
  PendingWhere,
  RoleModerator,
  RoleStreamer,
  type EventActor,
  type LiveEvent,
  type Lot,
  type LotHeader,
  type Op,
  type TeamMember,
} from '@/shared/api/contract'
import { applyOps, type LiveAuction } from './ops'
import { useAuctionStore } from './store'

/** How long a badge stays (PD-18). */
export const badgeDurationMs = 5_000

/** `integration` is Twitch (the only integration that acts on the board). */
export type ActorBadgeKind = 'streamer' | 'moderator' | 'integration'

export interface ActorBadge {
  /** The team member's name; null for Twitch, or a person no longer on the team. */
  readonly name: string | null
  readonly kind: ActorBadgeKind
}

/**
 * A human actor's change that other people should see. Announced politely to screen readers
 * by the board (the badge alone is visual); Twitch changes are not announced.
 */
export interface TeamChange {
  readonly badge: ActorBadge
  /** Lots that still exist after the change, in the order touched. */
  readonly lotIds: readonly string[]
  /** Bids added to the queue. */
  readonly queueBids: number
  /** Monotonic, so the same text announced twice is still a change. */
  readonly id: number
}

/**
 * The badge for an event by `actor`, as seen by user `selfId`: null for one's own actions,
 * system events and actors this client cannot tell from itself (no id).
 */
export function badgeFor(
  actor: EventActor,
  selfId: string | undefined,
  team: readonly TeamMember[],
): ActorBadge | null {
  if (actor.kind === 'integration') return { name: null, kind: 'integration' }
  if (actor.kind !== RoleStreamer && actor.kind !== RoleModerator) return null
  if (!actor.id || actor.id === selfId) return null
  const member = team.find((m) => m.userId === actor.id)
  return { name: member?.name || null, kind: actor.kind }
}

/** Header fields a person changes; `effective` alone moves with other lots' totals. */
function headerChanged(before: Lot | undefined, header: LotHeader): boolean {
  if (!before) return true
  return (
    before.name !== header.name ||
    before.number !== header.number ||
    before.type !== header.type ||
    before.pinned !== header.pinned ||
    before.lockedBp !== header.lockedBp ||
    before.total !== header.total ||
    JSON.stringify(before.links) !== JSON.stringify(header.links)
  )
}

export interface BadgeTargets {
  lots: string[]
  bids: string[]
  /** Bids added to the pending queue. */
  queueBids: number
}

/**
 * The lots and bids an event's ops name (§8 M4-07): `lot.add`, `lot.update`, `lot.remove`
 * and `bid.add` (its `where` lot and its bid). A `lot.update` that only moves `effective` (a
 * locked lot following the others' totals) is not the actor's change of that lot. `reset` (a
 * large rollback) names nothing. `before` is the state before the batch.
 */
export function badgeTargets(ops: readonly Op[], before: LiveAuction | undefined): BadgeTargets {
  const lots: string[] = []
  const bids: string[] = []
  let queueBids = 0
  for (const op of ops) {
    switch (op.op) {
      case 'lot.add':
        if (op.lot) lots.push(op.lot.id)
        break
      case 'lot.update':
        if (op.header && headerChanged(before?.lots[op.header.id], op.header))
          lots.push(op.header.id)
        break
      case 'lot.remove':
        if (op.lotId) lots.push(op.lotId)
        break
      case 'bid.add':
        if (op.where && op.where !== PendingWhere) lots.push(op.where)
        if (op.bid) bids.push(op.bid.id)
        if (op.where === PendingWhere) queueBids += 1
        break
    }
  }
  return { lots, bids, queueBids }
}

const useActorBadgesStore = defineStore('actorBadges', () => {
  const auction = useAuctionStore()
  const auth = useAuthStore()

  const lots = shallowReactive(new Map<string, ActorBadge>())
  const bids = shallowReactive(new Map<string, ActorBadge>())
  /** The latest teammate change, for the board's polite announcement. */
  const lastTeamChange = shallowRef<TeamChange | null>(null)
  const timers = new Set<ReturnType<typeof setTimeout>>()
  let changes = 0

  function clear(): void {
    for (const timer of timers) clearTimeout(timer)
    timers.clear()
    lots.clear()
    bids.clear()
    lastTeamChange.value = null
  }

  function onEvents(events: LiveEvent[], before: LiveAuction): void {
    const selfId = auth.me?.user.id
    const team = auction.team
    const created = new Set<ActorBadge>()
    let state = before
    for (const event of events) {
      if (event.seq <= state.seq) continue
      const prev = state
      state = applyOps(state, [event])
      if (event.ops.some((op) => op.op === 'reset')) {
        clear()
        created.clear()
        continue
      }
      const badge = badgeFor(event.actor, selfId, team)
      if (!badge) continue
      const targets = badgeTargets(event.ops, prev)
      if (targets.lots.length === 0 && targets.bids.length === 0) continue
      created.add(badge)
      // Latest wins: a later event replaces an earlier badge on the same row.
      for (const id of targets.lots) lots.set(id, badge)
      for (const id of targets.bids) bids.set(id, badge)
      if (badge.kind !== 'integration') {
        const existing = auction.live?.lots ?? {}
        const lotIds = [...new Set(targets.lots)].filter((id) => existing[id])
        if (lotIds.length > 0 || targets.queueBids > 0) {
          changes += 1
          lastTeamChange.value = { badge, lotIds, queueBids: targets.queueBids, id: changes }
        }
      }
    }
    if (created.size === 0) return
    // One timer per batch; it removes only the badges this batch set and nobody replaced since.
    const timer = setTimeout(() => {
      timers.delete(timer)
      for (const [id, badge] of lots) if (created.has(badge)) lots.delete(id)
      for (const [id, badge] of bids) if (created.has(badge)) bids.delete(id)
    }, badgeDurationMs)
    timers.add(timer)
  }

  const stopEvents = auction.onLiveEvents(onEvents)
  // Another auction (or none): the old badges name rows that are gone.
  const stopWatch = watch(
    () => auction.current?.id,
    (id, previous) => {
      if (id !== previous) clear()
    },
  )
  onScopeDispose(() => {
    stopEvents()
    stopWatch()
    clear()
  })

  return {
    /** The badge on a lot row, if any (reactive per id). */
    lot: (lotId: string): ActorBadge | undefined => lots.get(lotId),
    /** The badge on a bid card or bid row, if any (reactive per id). */
    bid: (bidId: string): ActorBadge | undefined => bids.get(bidId),
    lastTeamChange,
  }
})

/** The board's actor badges (shared by every component of the board). */
export function useActorBadges() {
  return useActorBadgesStore()
}
