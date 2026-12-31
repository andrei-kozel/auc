/**
 * Applies server ops to the client's copy of an auction (M1 design §6.4). Pure and generic:
 * no event-type knowledge, no totals or effective amounts computed here — the server sends
 * every changed header. Updates are immutable with structural sharing: an untouched lot keeps
 * its object identity, so views re-render only what changed.
 */
import {
  PendingWhere,
  type AuctionMeta,
  type AuctionState,
  type Bid,
  type BidCheck,
  type LiveEvent,
  type Limits,
  type Lot,
  type LotHeader,
  type Op,
  type Seal,
  type Spin,
  type TeamMember,
  type Timer,
  type Viewer,
  type WheelGame,
  type WheelRound,
} from '@/shared/api/contract'

export interface LiveAuction {
  seq: number
  meta: AuctionMeta
  timer: Timer
  /** Server order of lot ids. */
  lotOrder: string[]
  /** A changed lot is a new object; unchanged lots keep their identity. */
  lots: Record<string, Lot>
  pending: Bid[]
  limits: Limits
  /** The latest spin of the auction wheel (M2), null before the first. */
  spin: Spin | null
  /** The wheel game after its latest round (M7), null without one. */
  game: WheelGame | null
  /** The seal of the next verifiable spin or game (M7). */
  seal: Seal | null
  /** Lots taken off the wheel (M7); they stay in the auction. */
  wheelOut: string[]
  /**
   * What this user may do (M4, m4-design §7.2); absent (Grants off, or an older server) means
   * the streamer, who may do everything. Set by snapshots and `access` messages; ops keep it.
   */
  viewer?: Viewer
  /** The streamer and the active moderators (M4). Set by snapshots and `team` messages. */
  team?: TeamMember[]
}

/** Thrown when an event does not follow the state's seq (the caller must resync). */
export class OpsGapError extends Error {
  override readonly name = 'OpsGapError'

  constructor(
    readonly expected: number,
    readonly got: number,
  ) {
    super(`ops: expected seq ${expected}, got ${got}`)
  }
}

const noIds: string[] = []

export function fromState(state: AuctionState): LiveAuction {
  const lots: Record<string, Lot> = {}
  const lotOrder: string[] = []
  for (const lot of state.lots ?? []) {
    if (lots[lot.id]) continue
    lots[lot.id] = { ...lot, bids: [...(lot.bids ?? [])] }
    lotOrder.push(lot.id)
  }
  const live: LiveAuction = {
    seq: state.seq,
    meta: state.auction,
    timer: state.timer,
    lotOrder,
    lots,
    pending: [...(state.pending ?? [])],
    limits: state.limits,
    // Absent from servers before M2.
    spin: state.spin ?? null,
    // Absent from servers before M7.
    game: state.game ?? null,
    seal: state.seal ?? null,
    wheelOut: state.wheelOut ?? noIds,
  }
  // Absent from servers before M4 (and the viewer with Grants off).
  if (state.viewer) live.viewer = state.viewer
  if (state.team) live.team = state.team
  return live
}

/** The inverse of `fromState` (lots in client order). */
export function toState(live: LiveAuction): AuctionState {
  const state: AuctionState = {
    seq: live.seq,
    auction: live.meta,
    timer: live.timer,
    lots: live.lotOrder.map((id) => live.lots[id]).filter((lot): lot is Lot => lot !== undefined),
    pending: live.pending,
    limits: live.limits,
    spin: live.spin,
    game: live.game,
    seal: live.seal,
    wheelOut: live.wheelOut,
  }
  if (live.viewer) state.viewer = live.viewer
  if (live.team) state.team = live.team
  return state
}

function clamp(index: number | undefined, length: number): number {
  if (index === undefined || !Number.isFinite(index)) return length
  return Math.min(Math.max(0, Math.trunc(index)), length)
}

function headerOf(header: LotHeader): LotHeader {
  // Only header fields: absent optional fields (e.g. lockedBp) must stay absent.
  const { bids: _ignored, ...rest } = header as LotHeader & { bids?: unknown }
  void _ignored
  return rest
}

/** A mutable working copy that copies each container at most once per `applyOps` call. */
class Draft {
  seq: number
  meta: AuctionMeta
  timer: Timer
  limits: Limits
  spin: Spin | null
  game: WheelGame | null
  seal: Seal | null
  wheelOut: string[]
  private order: string[]
  private orderCopied = false
  private lots: Record<string, Lot>
  private lotsCopied = false
  private pending: Bid[]
  private pendingCopied = false
  /** Lots already replaced by a new object in this call (safe to mutate their bid arrays). */
  private freshLots = new Set<string>()

  constructor(private readonly base: LiveAuction) {
    this.seq = base.seq
    this.meta = base.meta
    this.timer = base.timer
    this.limits = base.limits
    this.spin = base.spin
    this.game = base.game
    this.seal = base.seal
    this.wheelOut = base.wheelOut
    this.order = base.lotOrder
    this.lots = base.lots
    this.pending = base.pending
  }

  private writableOrder(): string[] {
    if (!this.orderCopied) {
      this.order = [...this.order]
      this.orderCopied = true
    }
    return this.order
  }

  private writableLots(): Record<string, Lot> {
    if (!this.lotsCopied) {
      this.lots = { ...this.lots }
      this.lotsCopied = true
    }
    return this.lots
  }

  private writablePending(): Bid[] {
    if (!this.pendingCopied) {
      this.pending = [...this.pending]
      this.pendingCopied = true
    }
    return this.pending
  }

  /** A lot whose `bids` array may be mutated (copied on first write). */
  private writableLot(id: string): Lot | undefined {
    const lot = this.lots[id]
    if (!lot) return undefined
    if (this.freshLots.has(id)) return lot
    const copy = { ...lot, bids: [...lot.bids] }
    this.writableLots()[id] = copy
    this.freshLots.add(id)
    return copy
  }

  /** A `reset` op (shared by every subscriber) carries no viewer or team: the base's stay. */
  reset(state: AuctionState): void {
    const next = fromState(state)
    this.seq = next.seq
    this.meta = next.meta
    this.timer = next.timer
    this.limits = next.limits
    this.spin = next.spin
    this.game = next.game
    this.seal = next.seal
    this.wheelOut = next.wheelOut
    this.order = next.lotOrder
    this.orderCopied = true
    this.lots = next.lots
    this.lotsCopied = true
    this.pending = next.pending
    this.pendingCopied = true
    this.freshLots = new Set(next.lotOrder)
  }

  addLot(lot: Lot, index: number | undefined): void {
    const order = this.writableOrder()
    if (this.lots[lot.id]) {
      const at = order.indexOf(lot.id)
      if (at !== -1) order.splice(at, 1)
    }
    this.writableLots()[lot.id] = { ...lot, bids: [...(lot.bids ?? [])] }
    this.freshLots.add(lot.id)
    order.splice(clamp(index, order.length), 0, lot.id)
  }

  updateLot(header: LotHeader): void {
    const current = this.lots[header.id]
    if (!current) return
    this.writableLots()[header.id] = { ...headerOf(header), bids: current.bids }
    // The bids array is shared with the previous object: copy before mutating it.
    this.freshLots.delete(header.id)
  }

  removeLot(id: string): void {
    if (!this.lots[id]) return
    delete this.writableLots()[id]
    this.freshLots.delete(id)
    const order = this.writableOrder()
    const at = order.indexOf(id)
    if (at !== -1) order.splice(at, 1)
  }

  orderLots(ids: string[]): void {
    const seen = new Set<string>()
    const next: string[] = []
    for (const id of ids) {
      if (this.lots[id] && !seen.has(id)) {
        seen.add(id)
        next.push(id)
      }
    }
    for (const id of this.order) if (!seen.has(id) && this.lots[id]) next.push(id)
    this.order = next
    this.orderCopied = true
  }

  addBid(where: string, bid: Bid, index: number | undefined): void {
    if (where === PendingWhere) {
      const pending = this.writablePending()
      pending.splice(clamp(index, pending.length), 0, bid)
      return
    }
    const lot = this.writableLot(where)
    if (!lot) return
    lot.bids.splice(clamp(index, lot.bids.length), 0, bid)
  }

  removeBid(bidId: string): void {
    const at = this.pending.findIndex((bid) => bid.id === bidId)
    if (at !== -1) {
      this.writablePending().splice(at, 1)
      return
    }
    for (const id of this.order) {
      const lot = this.lots[id]
      if (!lot) continue
      const index = lot.bids.findIndex((bid) => bid.id === bidId)
      if (index === -1) continue
      this.writableLot(id)?.bids.splice(index, 1)
      return
    }
  }

  /** Only queued bids carry a check; absent means there is none. */
  setCheck(bidId: string, check: BidCheck | undefined): void {
    const at = this.pending.findIndex((bid) => bid.id === bidId)
    const bid = this.pending[at]
    if (!bid) return
    const { check: _old, ...rest } = bid
    void _old
    this.writablePending()[at] = check ? { ...rest, check } : rest
  }

  rename(names: Record<string, string>): void {
    // Own keys only: a participant id like "toString" must not find Object.prototype members.
    const nameOf = (id: string): string | undefined =>
      Object.prototype.hasOwnProperty.call(names, id) ? names[id] : undefined
    const rename = (bid: Bid): Bid => {
      const nickname = nameOf(bid.participantId)
      return nickname === undefined || nickname === bid.nickname ? bid : { ...bid, nickname }
    }
    if (this.pending.some((bid) => nameOf(bid.participantId) !== undefined)) {
      this.pending = this.pending.map(rename)
      this.pendingCopied = true
    }
    for (const id of this.order) {
      const lot = this.lots[id]
      if (!lot || !lot.bids.some((bid) => nameOf(bid.participantId) !== undefined)) continue
      this.writableLots()[id] = { ...lot, bids: lot.bids.map(rename) }
      this.freshLots.add(id)
    }
  }

  /** A round moves the game on: what is left, and who left in it. */
  playRound(round: WheelRound): void {
    if (!this.game) return
    this.game = {
      ...this.game,
      left: round.left,
      out: [...this.game.out, ...round.out],
      round: round.round,
    }
  }

  apply(op: Op): void {
    switch (op.op) {
      case 'auction':
        if (op.auction) this.meta = op.auction
        return
      case 'timer':
        if (op.timer) this.timer = op.timer
        return
      case 'lot.add':
        if (op.lot) this.addLot(op.lot, op.index)
        return
      case 'lot.update':
        if (op.header) this.updateLot(op.header)
        return
      case 'lot.remove':
        if (op.lotId) this.removeLot(op.lotId)
        return
      case 'lot.order':
        if (op.lotIds) this.orderLots(op.lotIds)
        return
      case 'bid.add':
        if (op.bid && op.where) this.addBid(op.where, op.bid, op.index)
        return
      case 'bid.remove':
        if (op.bidId) this.removeBid(op.bidId)
        return
      case 'bid.check':
        if (op.bidId) this.setCheck(op.bidId, op.check)
        return
      case 'names':
        if (op.names) this.rename(op.names)
        return
      case 'reset':
        if (op.state) this.reset(op.state)
        return
      case 'spin':
        // A new spin; without one the spin is cleared.
        this.spin = op.spin ?? null
        return
      case 'spin.current':
        // Staleness flips without resending the spin.
        if (this.spin && typeof op.current === 'boolean' && this.spin.current !== op.current)
          this.spin = { ...this.spin, current: op.current }
        return
      case 'game':
        this.game = op.game ?? null
        return
      case 'game.round':
        if (op.round) this.playRound(op.round)
        return
      case 'game.current':
        if (this.game && typeof op.current === 'boolean' && this.game.current !== op.current)
          this.game = { ...this.game, current: op.current }
        return
      case 'seal':
        this.seal = op.seal ?? null
        return
      case 'wheel.out':
        this.wheelOut = op.lotIds ?? noIds
        return
      default:
        // An op from a newer server: ignore (the next snapshot corrects anything missed).
        return
    }
  }

  result(): LiveAuction {
    if (
      !this.orderCopied &&
      !this.lotsCopied &&
      !this.pendingCopied &&
      this.seq === this.base.seq &&
      this.meta === this.base.meta &&
      this.timer === this.base.timer &&
      this.limits === this.base.limits &&
      this.spin === this.base.spin &&
      this.game === this.base.game &&
      this.seal === this.base.seal &&
      this.wheelOut === this.base.wheelOut
    )
      return this.base
    const next: LiveAuction = {
      seq: this.seq,
      meta: this.meta,
      timer: this.timer,
      lotOrder: this.order,
      lots: this.lots,
      pending: this.pending,
      limits: this.limits,
      spin: this.spin,
      game: this.game,
      seal: this.seal,
      wheelOut: this.wheelOut,
    }
    // No op changes them (M4): they come from snapshots and the access and team messages.
    if (this.base.viewer) next.viewer = this.base.viewer
    if (this.base.team) next.team = this.base.team
    return next
  }
}

/**
 * Applies events in order: each event's ops in array order, then `seq = event.seq`.
 * Events at or below the current seq are skipped; a gap throws `OpsGapError`.
 */
export function applyOps(state: LiveAuction, events: readonly LiveEvent[]): LiveAuction {
  const draft = new Draft(state)
  for (const event of events) {
    if (event.seq <= draft.seq) continue
    if (event.seq !== draft.seq + 1) throw new OpsGapError(draft.seq + 1, event.seq)
    for (const op of event.ops ?? []) draft.apply(op)
    draft.seq = event.seq
  }
  return draft.result()
}
