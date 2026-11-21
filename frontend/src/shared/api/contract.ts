/**
 * M1/M2 API and realtime shapes (m1-design.md §5, §6, §8; m2-design.md §7) for the features.
 *
 * Thin adapter over the generated types: everything the backend already generates (tygo,
 * `./generated/`) is re-exported from there; only the wire-type → payload map, a few narrow
 * string unions and client-side limits are written here. Features import from this file only.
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

// ── Wheel (M2, m2-design §7) ────────────────────────────────────────────────────────────

export type {
  CenterImage,
  OwnSpinRequest,
  OwnWheel,
  OwnWheelWrite,
  Spin,
  WheelDuration,
  WheelSegment,
  WheelSettings,
  WheelSlot,
} from './generated/dto'
export type { WheelItem } from './generated/commands'
export {
  CodeSpinInProgress,
  CodeSpinStale,
  CodeTimerRunning,
  CodeWheelEmpty,
} from './generated/dto'
export { MsgWheel } from './generated/realtime'

/** Built-in centre images (m2-design §7.2), in picker order. */
export const CenterImageBuiltins = ['logo', 'star', 'crown', 'gift', 'trophy', 'dice'] as const
export type CenterImageBuiltin = (typeof CenterImageBuiltins)[number]

/** Domain limits (m2-design §2.1); the server checks them again. */
export const MinSpinMs = 1_000
export const MaxSpinMs = 60_000
export const MaxDividing = 8
export const DivideMinShareBP = 1_000
export const MaxWheelTotal = Number.MAX_SAFE_INTEGER
export const MaxWheelItems = 2_000
export const MaxCenterImageUrlLength = 2_048

export type TimerState = 'stopped' | 'running' | 'paused'
export type QueueSort = 'oldest' | 'newest' | 'lowest' | 'highest'
export type LotSort = 'amount' | 'number'

// ── Saves, import and export (§8.2, §8.3) ───────────────────────────────────────────────

export type { LotsFile, Save, SaveList, SaveSummary, SaveWriteRequest } from './generated/dto'
export {
  LotsFileFormat,
  LotsFileVersion,
  MaxNamedSaves,
  SaveKindAutosave,
  SaveKindNamed,
  SaveKindSafety,
} from './generated/dto'
export type { SavedLot, SplitPart } from './generated/commands'

export type SaveKind = 'named' | 'autosave' | 'safety'

// ── Commands (§2.5, generated/commands.ts) ──────────────────────────────────────────────

import type * as cmd from './generated/commands'

/** Wire type → payload (the generated structs; `mode` narrowed to the two wire values). */
export interface CommandPayloads {
  'lot.add': cmd.AddLot
  'lot.rename': cmd.RenameLot
  'lot.delete': cmd.DeleteLot
  'lot.addCost': cmd.AddCost
  'lot.setAmount': cmd.SetLotAmount
  'lot.pin': cmd.PinLot
  'lot.lock': cmd.LockLot
  'lot.merge': cmd.MergeLots
  'lots.clear': cmd.ClearLots
  'lots.replace': cmd.ReplaceLots & { mode: 'replace' | 'append' }
  'bid.remove': cmd.RemoveBid
  'queue.add': cmd.AddPendingBid
  'queue.place': cmd.PlacePendingBid
  'queue.createLot': cmd.CreateLotFromBid
  'queue.split': cmd.SplitBid
  'queue.delete': cmd.DeletePendingBid
  'timer.start': cmd.StartTimer
  'timer.pause': cmd.PauseTimer
  'timer.reset': cmd.ResetTimer
  'timer.add': cmd.AddTime
  'timer.set': cmd.SetTime
  'auction.rename': cmd.RenameAuction
  'auction.setType': cmd.SetAuctionType
  'auction.end': cmd.EndAuction
  'wheel.spin': cmd.WheelSpin
  'wheel.confirm': cmd.WheelConfirm
  undo: cmd.Undo
}

export type CommandType = keyof CommandPayloads

/** Limits the client checks before sending (the server validates again; §2.1). */
export const MaxLotNameLength = 200
export const MaxAuctionNameLength = 100
export const MaxTypeLabelLength = 40
export const MaxNicknameLength = 64
export const MaxMessageLength = 500
export const MaxBidAmount = 1_000_000_000
/** Bid records per auction at the server's default config (MAX_BIDS_PER_AUCTION). */
export const MaxBidsPerAuction = 10_000
/**
 * Largest amount of one saved or imported lot (domain ValidateSavedLots: MaxBids × MaxBidAmount,
 * 1e13), so a big lot exported from the board imports back.
 */
export const MaxSavedLotAmount = MaxBidsPerAuction * MaxBidAmount
export const MaxTimerMs = 86_400_000
export const MaxSplitParts = 20
export const MaxMergeSources = 50
export const MaxSaveNameLength = 100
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
