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
  BidCheck,
  CheckItem,
  CheckVerdict,
  CommandRequest,
  CommandResult,
  CreateAuctionRequest,
  CurrentAuction,
  CustomAuctionType,
  DisplaySettings,
  DisplayView,
  EventActor,
  ExtendRule,
  Invite,
  InviteCreate,
  InviteCreated,
  InvitePreview,
  Limits,
  Link,
  LiveEvent,
  Lot,
  LotHeader,
  Moderating,
  ModeratingList,
  Moderator,
  ModeratorList,
  ModeratorUpdate,
  Op,
  Settings,
  TeamMember,
  Timer,
  TimerSettings,
  VerifyResult,
  Viewer,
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

// ── Team (M4, m4-design §6.2, §7.3) ─────────────────────────────────────────────────────

export {
  AccessRoleModerator,
  AccessRoleNone,
  MsgAccess,
  MsgModerators,
  MsgTeam,
} from './generated/realtime'
export { RoleModerator, RoleStreamer } from './generated/dto'

// ── Wheel (M2, m2-design §7; games and seals M7, m7-wheels-design) ───────────────────────

import type { WheelGame, WheelSettings } from './generated/dto'

export type {
  CenterImage,
  OwnGameStart,
  OwnSpinRequest,
  OwnSpinResult,
  OwnWheel,
  OwnWheelWrite,
  Seal,
  Spin,
  WheelDuration,
  WheelGame,
  WheelRound,
  WheelSegment,
  WheelSettings,
  WheelSlot,
} from './generated/dto'
export type { WheelItem } from './generated/commands'
export {
  CodeGameRunning,
  CodeSealRequired,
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

/** Wheel games (m7-wheels-design §2, §6); the server checks these again. */
export const MinGameGroup = 2
export const MaxGameGroup = 4
export const MinGameShow = 2
export const MaxGameShow = 50
export const MinRoundMs = 2_000
export const MaxRoundMs = 60_000
/** How the wheel is played: one spin, or one of the games. */
export type WheelFormat = WheelSettings['format']
export type GameFormat = WheelGame['format']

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
  'lot.delete': cmd.DeleteLot & PaidBidsField
  'lot.addCost': cmd.AddCost
  'lot.setAmount': cmd.SetLotAmount
  'lot.pin': cmd.PinLot
  'lot.lock': cmd.LockLot
  'lot.merge': cmd.MergeLots
  'lots.clear': cmd.ClearLots & PaidBidsField
  'lots.replace': cmd.ReplaceLots & { mode: 'replace' | 'append' } & PaidBidsField
  'bid.remove': cmd.RemoveBid & PaidBidsField
  'queue.add': cmd.AddPendingBid
  'queue.place': cmd.PlacePendingBid
  'queue.createLot': cmd.CreateLotFromBid
  'queue.split': cmd.SplitBid
  'queue.delete': cmd.DeletePendingBid & PaidBidsField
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
  'wheel.start': cmd.WheelStart
  'wheel.cancel': cmd.WheelCancel
  'wheel.exclude': cmd.WheelExclude
  'wheel.seal': cmd.WheelSeal
  undo: cmd.Undo
  rollback: cmd.Rollback
  'ai.choose': cmd.ChooseCheckItem
  'ai.override': cmd.OverrideCheck
  'ai.recheck': cmd.RecheckBid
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
/** Events one undo may take back, the action and its dependents together (m4-design §4.3). */
export const MaxUndoTargets = 50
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

// ── M3 Twitch channel points (m3-design §7) ─────────────────────────────────────────────

export type {
  BidsSettings,
  Integration,
  IntegrationList,
  ListeningRequest,
  Redemption,
  RedemptionAction,
  RedemptionActionResult,
  RedemptionList,
  RedemptionSkip,
  SettleGroupSummary,
  SettleModeSummary,
  SettlePreview,
  SettleRequest,
  SettleResult,
  TwitchReward,
  TwitchRewards,
  TwitchRewardSpec,
  TwitchRewardsWrite,
} from './generated/dto'
export {
  CodeNotConnected,
  CodeNotEnded,
  CodePaidChoiceRequired,
  CodeUnsettledRedemptions,
} from './generated/dto'
export { MsgIntegrations, MsgRedemptions } from './generated/realtime'

/**
 * What happens to channel-point bids a removal takes out of the auction (§2.2): `refund`
 * returns the points (redemptions CANCELED), `accept` removes without refund (FULFILLED).
 * Narrowed from the generated `string`.
 */
export type PaidChoice = 'refund' | 'accept'

/** The `paidBids` field of the five removal commands, narrowed to the two wire values. */
export interface PaidBidsField {
  paidBids?: PaidChoice
}

export type AutoAdd = 'always' | 'whenMatches' | 'never'
export type NameFrom = 'message' | 'username'
export const AutoAddModes: readonly AutoAdd[] = ['always', 'whenMatches', 'never']
export const NameFromModes: readonly NameFrom[] = ['message', 'username']

export type IntegrationStatus = 'active' | 'paused' | 'reconnecting' | 'error' | 'needs_reauth'
export type TwitchRewardState = 'pending' | 'ok' | 'error' | 'missing' | 'retiring'
export type RedemptionView = 'unsettled' | 'recent'
export type RedemptionActionKind = 'accept' | 'refund'

export type SettleMode =
  'acceptAll' | 'refundAll' | 'refundAllExceptWinner' | 'refundAllExceptFirst'
export const SettleModes: readonly SettleMode[] = [
  'acceptAll',
  'refundAll',
  'refundAllExceptWinner',
  'refundAllExceptFirst',
]
export type SettleGroup = 'winner' | 'first' | 'other'

/** Reward set rules (§5.4); the server checks them again. */
export const MaxRewardTitleLength = 45
export const MaxRewardPrefixLength = 30
export const MaxRewardPromptLength = 200
export const MaxRewards = 20
export const MaxRewardCost = 1_000_000_000
