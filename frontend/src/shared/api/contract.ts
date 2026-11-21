/**
 * M1 API and realtime shapes, written from `docs/architecture/m1-design.md` (§5, §6, §8).
 *
 * Thin adapter: the backend generates the real types into `./generated/` (tygo). Until those
 * files carry the M1 shapes, features import from here, so switching to the generated types
 * is a change to this file only. Keep every shape exactly as the design doc states it.
 */
import type { Link } from './generated/dto'

export type { Link }

// ── Auction state (§6.3) ────────────────────────────────────────────────────────────────

export type AuctionStatus = 'live' | 'ended'
export type TimerState = 'stopped' | 'running' | 'paused'
export type EndMethod = 'topBid' | 'none'

export interface Winner {
  /** Empty when method = none. */
  lotId?: string
  lotName?: string
  total: number
  effective: number
  method: EndMethod | string
}

export interface AuctionMeta {
  id: string
  name: string
  /** games|movies|series|anime|videos|other|custom:<id> */
  type: string
  /** Display name of a custom type; "" for built-ins. */
  typeLabel: string
  status: AuctionStatus | string
  createdAt: string
  endedAt?: string
  winner?: Winner
}

export interface Timer {
  state: TimerState | string
  /** running: deadline, Unix ms (server clock). */
  endsAtMs?: number
  /** stopped/paused: the value shown. */
  remainingMs: number
  /** Time run before the current run. */
  runMs: number
  /** running: when the current run started, Unix ms. */
  runningSinceMs?: number
}

export interface Limits {
  maxBids: number
  maxLots: number
}

export interface LotHeader {
  id: string
  number: number
  name: string
  type?: string
  links: Link[]
  pinned: boolean
  /** Locked share in basis points (1..9999); absent = unlocked. */
  lockedBp?: number
  total: number
  /** Effective amount (locked lots: derived from the unlocked total). Drives the chance. */
  effective: number
}

export interface Bid {
  id: string
  participantId: string
  nickname: string
  message?: string
  /** Present for users with View amounts (always for the streamer). */
  amount?: number
  originalAmount?: number
  currency?: string
  source: string
  createdAt: string
  placedBy: string
  splitGroupId?: string
  fromQueue?: boolean
}

export interface Lot extends LotHeader {
  bids: Bid[]
}

export interface AuctionState {
  seq: number
  auction: AuctionMeta
  timer: Timer
  /** Server order. */
  lots: Lot[]
  /** Queue order (arrival); display sort is client-side. */
  pending: Bid[]
  limits: Limits
}

// ── Live events and ops (§6.3, §6.4) ────────────────────────────────────────────────────

export interface EventActor {
  kind: string
  id?: string
}

export type OpKind =
  | 'auction'
  | 'timer'
  | 'lot.add'
  | 'lot.update'
  | 'lot.remove'
  | 'lot.order'
  | 'bid.add'
  | 'bid.remove'
  | 'names'
  | 'reset'

export interface Op {
  op: OpKind | string
  auction?: AuctionMeta
  timer?: Timer
  lot?: Lot
  header?: LotHeader
  lotId?: string
  lotIds?: string[]
  /** bid.add: a lot id or "pending". */
  where?: string
  index?: number
  bid?: Bid
  bidId?: string
  names?: Record<string, string>
  state?: AuctionState
}

export const PendingWhere = 'pending'

export interface LiveEvent {
  seq: number
  type: string
  at: string
  actor: EventActor
  causation?: number
  ops: Op[]
}

// ── Realtime protocol additions (§6.1) ──────────────────────────────────────────────────

export const MsgSnapshot = 'snapshot'
export const MsgEvents = 'events'
export const MsgSettings = 'settings'

// ── HTTP (§5) ───────────────────────────────────────────────────────────────────────────

export interface CreateAuctionRequest {
  name: string
  type: string
}

export interface AuctionSummary {
  id: string
  name: string
  type: string
  typeLabel: string
  status: AuctionStatus | string
  createdAt: string
  endedAt?: string
  winner?: Winner
  /** Ended auctions only. */
  lotCount?: number
  bidCount?: number
  total?: number
}

export interface CurrentAuction {
  auction: AuctionSummary | null
}

export interface AuctionList {
  items: AuctionSummary[]
  nextCursor?: string
}

export interface CommandRequest {
  clientCmdId: string
  type: string
  payload: unknown
  expectSeq?: number
}

export interface CommandResult {
  seq: number
  /** 0 = nothing changed. */
  firstSeq: number
}

export interface VerifyResult {
  ok: boolean
  seq: number
  problems: string[]
}

/** Error codes added in M1 (§4.9, §5); the M0 ones are in generated/dto. */
export const CodeInvalid = 'invalid'
export const CodeUnknownCommand = 'unknown_command'
export const CodeAuctionNotFound = 'auction_not_found'
export const CodeLimit = 'limit'
export const CodeEnded = 'ended'
export const CodeNotInvertible = 'not_invertible'
export const CodeDependents = 'dependents'
export const CodeLiveAuctionExists = 'live_auction_exists'
export const CodeHandleRequired = 'handle_required'
export const CodeBusy = 'busy'
export const CodeSaveNameTaken = 'save_name_taken'
export const CodeSaveReadonly = 'save_readonly'

// ── Settings (§8.1) ─────────────────────────────────────────────────────────────────────

export interface ExtendRule {
  enabled: boolean
  ms: number
}

export interface TimerSettings {
  initialMs: number
  stepMs: number
  extendOnNewLot: ExtendRule
  extendOnLeaderChange: ExtendRule
  extendOnBid: ExtendRule
  skipAboveMs: number
  showTotalTime: boolean
}

export type QueueSort = 'oldest' | 'newest' | 'lowest' | 'highest'
export type LotSort = 'amount' | 'number'

export interface DisplaySettings {
  showChances: boolean
  hideAmounts: boolean
  pinning: boolean
  queueSort: QueueSort | string
  lotSort: LotSort | string
}

export interface CustomAuctionType {
  id: string
  name: string
}

export interface Settings {
  version: number
  timer: TimerSettings
  display: DisplaySettings
  auctionTypes: CustomAuctionType[]
}

// ── Saves, import and export (§8.2, §8.3) ───────────────────────────────────────────────

export interface SavedLot {
  name: string
  amount: number
  type?: string
  links?: Link[]
  pinned?: boolean
  lockedBp?: number
}

export type SaveKind = 'named' | 'autosave' | 'safety'

/**
 * A save as listed and fetched. The doc names `Save` and `SaveList` without fields; these are
 * the `saves` columns (§3). `lots` is only present on `GET /saves/{id}`.
 */
export interface Save {
  id: string
  kind: SaveKind | string
  name: string
  auctionType: string
  typeLabel: string
  lots?: SavedLot[]
  lotCount: number
  total: number
  createdAt: string
  updatedAt: string
}

export interface SaveList {
  items: Save[]
}

export interface SaveWriteRequest {
  name: string
  lots?: SavedLot[]
  fromAuctionId?: string
}

export const LotsFileFormat = 'auc.lots'
export const LotsFileVersion = 1

export interface LotsFile {
  format: string
  version: number
  exportedAt: string
  name: string
  auctionType: string
  typeLabel?: string
  lots: SavedLot[]
}

// ── Commands (§2.5; generated/commands.ts once B generates it) ──────────────────────────

export interface SplitPart {
  lotId: string
  amount: number
}

/** Wire type → payload. */
export interface CommandPayloads {
  'lot.add': { name: string; amount?: number }
  'lot.rename': { lotId: string; name: string }
  'lot.delete': { lotId: string }
  'lot.addCost': { lotId: string; amount: number }
  'lot.setAmount': { lotId: string; amount: number }
  'lot.pin': { lotId: string; pinned: boolean }
  'lot.lock': { lotId: string; lockedBp: number | null }
  'lot.merge': { targetLotId: string; sourceLotIds: string[] }
  'lots.clear': Record<string, never>
  'lots.replace': {
    mode: 'replace' | 'append'
    reason: 'load' | 'import'
    sourceName?: string
    lots: SavedLot[]
  }
  'bid.remove': { lotId: string; bidId: string }
  'queue.add': { nickname: string; message: string; amount: number }
  'queue.place': { bidId: string; lotId: string }
  'queue.createLot': { bidId: string; name: string }
  'queue.split': { bidId: string; parts: SplitPart[] }
  'queue.delete': { bidId: string }
  'timer.start': Record<string, never>
  'timer.pause': Record<string, never>
  'timer.reset': Record<string, never>
  'timer.add': { deltaMs: number }
  'timer.set': { remainingMs: number }
  'auction.rename': { name: string }
  'auction.setType': { type: string; typeLabel?: string }
  'auction.end': { winnerLotId: string | null }
  undo: { seqs: number[] }
}

export type CommandType = keyof CommandPayloads

/** Limits the client checks before sending (the server validates again; §2.1). */
export const MaxLotNameLength = 200
export const MaxAuctionNameLength = 100
export const MaxTypeLabelLength = 40
export const MaxNicknameLength = 64
export const MaxMessageLength = 500
export const MaxBidAmount = 1_000_000_000
export const MaxTimerMs = 86_400_000
export const MaxSplitParts = 20
export const MaxMergeSources = 50
export const MaxSaveNameLength = 100
export const MaxNamedSaves = 50
export const MaxCustomTypes = 20
export const BuiltinAuctionTypes = [
  'games',
  'movies',
  'series',
  'anime',
  'videos',
  'other',
] as const
export type BuiltinAuctionType = (typeof BuiltinAuctionTypes)[number]
