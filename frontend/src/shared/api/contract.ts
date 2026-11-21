/**
 * M1 API and realtime shapes (docs/architecture/m1-design.md §5, §6, §8) for the features.
 *
 * Thin adapter over the generated types: everything the backend already generates (tygo,
 * `./generated/`) is re-exported from there; the shapes it does not generate yet (saves,
 * the lots file, typed command payloads) are written here from the design doc. Features import
 * from this file only, so picking up new generated types is a change here.
 */
export type {
  AuctionList,
  AuctionMeta,
  AuctionState,
  AuctionSummary,
  Bid,
  CommandRequest,
  CommandResult,
  CreateAuctionRequest,
  CurrentAuction,
  CustomAuctionType,
  DisplaySettings,
  EventActor,
  ExtendRule,
  Limits,
  Link,
  LiveEvent,
  Lot,
  LotHeader,
  Op,
  Settings,
  Timer,
  TimerSettings,
  VerifyResult,
  Winner,
} from './generated/dto'
export {
  CodeAuctionNotFound,
  CodeBusy,
  CodeDependents,
  CodeEnded,
  CodeHandleRequired,
  CodeInvalid,
  CodeLimit,
  CodeLiveAuctionExists,
  CodeNotInvertible,
  CodeSaveNameTaken,
  CodeSaveReadonly,
  CodeUnknownCommand,
  LimitBids,
  LimitLots,
  LimitSaves,
  WherePending as PendingWhere,
} from './generated/dto'
export { MsgEvents, MsgSettings, MsgSnapshot } from './generated/realtime'

import type { Link } from './generated/dto'

export type TimerState = 'stopped' | 'running' | 'paused'
export type QueueSort = 'oldest' | 'newest' | 'lowest' | 'highest'
export type LotSort = 'amount' | 'number'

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
