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
  Timer,
  TimerSettings,
  VerifyResult,
  Winner,
} from './generated/dto'
import type { Bid as GeneratedBid, Settings as GeneratedSettings } from './generated/dto'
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

// ── M3 Twitch channel points (m3-design §7) ─────────────────────────────────────────────
//
// Hand-written from m3-design §7.2 until the backend's generated types land on `m3`; then these
// become re-exports from ./generated like the sections above.

/**
 * What happens to channel-point bids a removal takes out of the auction (§2.2): `refund`
 * returns the points (redemptions CANCELED), `accept` removes without refund (FULFILLED).
 */
export type PaidChoice = 'refund' | 'accept'
export const PaidRefund: PaidChoice = 'refund'
export const PaidAccept: PaidChoice = 'accept'

/** The optional `paidBids` field of the five removal commands (required when paid bids go). */
export interface PaidBidsField {
  paidBids?: PaidChoice
}

/** A privileged bid; paid bids (and their split parts) carry the inbox id of their redemption. */
export type Bid = GeneratedBid & { redemptionId?: string }

/** Settings → Bids (§7.2): how channel-point redemptions enter the auction. */
export interface BidsSettings {
  autoAdd: AutoAdd | string
  nameFrom: NameFrom | string
}
export type AutoAdd = 'always' | 'whenMatches' | 'never'
export type NameFrom = 'message' | 'username'
export const AutoAddModes: readonly AutoAdd[] = ['always', 'whenMatches', 'never']
export const NameFromModes: readonly NameFrom[] = ['message', 'username']

/** The streamer's server settings; M3 adds `bids` (a PUT without it keeps the stored one). */
export type Settings = GeneratedSettings & { bids: BidsSettings }

export type IntegrationStatus = 'active' | 'paused' | 'reconnecting' | 'error' | 'needs_reauth'

export interface Integration {
  provider: string
  connected: boolean
  status?: IntegrationStatus | string
  errorCode?: string
  login?: string
  listening: boolean
  version: number
  /** Open redemptions of ended auctions. */
  unsettled: number
  connectedAt?: string
}
export interface IntegrationList {
  items: Integration[]
}
export interface ListeningRequest {
  listening: boolean
}

export type TwitchRewardState = 'pending' | 'ok' | 'error' | 'missing' | 'retiring'
export interface TwitchReward {
  cost: number
  color: string
  title: string
  state: TwitchRewardState | string
  errorCode?: string
  enabled: boolean
  paused: boolean
}
export interface TwitchRewards {
  version: number
  prefix: string
  inputRequired: boolean
  prompt: string
  bindToTimer: boolean
  rewards: TwitchReward[]
}
export interface TwitchRewardSpec {
  cost: number
  color: string
}
export interface TwitchRewardsWrite {
  version: number
  prefix: string
  inputRequired: boolean
  prompt: string
  bindToTimer: boolean
  /** 1..20, order = position. */
  rewards: TwitchRewardSpec[]
}

export interface Redemption {
  id: string
  source: string
  nickname: string
  message?: string
  amount: number
  receivedAt: string
  state: 'pending' | 'delivered' | 'dropped' | string
  /** dropped: no_auction | cap | canceled */
  reason?: string
  auctionId?: string
  auctionName?: string
  status: 'unfulfilled' | 'fulfilled' | 'canceled' | 'unknown' | string
  /** In progress: the status asked of Twitch. */
  wanted?: string
  statusError?: string
}
export interface RedemptionList {
  items: Redemption[]
  nextCursor?: string
  unsettled: number
}
export type RedemptionView = 'unsettled' | 'recent'
export type RedemptionActionKind = 'accept' | 'refund'
export interface RedemptionAction {
  action: RedemptionActionKind
  ids: string[]
}
export interface RedemptionSkip {
  id: string
  /** not_found | settled | in_progress | live_auction */
  reason: string
}
export interface RedemptionActionResult {
  accepted: number
  refunded: number
  skipped: RedemptionSkip[]
}

export type SettleMode =
  'acceptAll' | 'refundAll' | 'refundAllExceptWinner' | 'refundAllExceptFirst'
export const SettleModes: readonly SettleMode[] = [
  'acceptAll',
  'refundAll',
  'refundAllExceptWinner',
  'refundAllExceptFirst',
]
export type SettleGroup = 'winner' | 'first' | 'other'
export interface SettleGroupSummary {
  group: SettleGroup | string
  count: number
  amount: number
  topNickname?: string
  topAmount?: number
}
/** Exact per-mode totals, when the server sends them (proposed addition to §7.2). */
export interface SettleModeSummary {
  mode: SettleMode | string
  accepted: number
  acceptedAmount: number
  refunded: number
  refundedAmount: number
}
export interface SettlePreview {
  auctionId: string
  count: number
  limit: number
  hasWinner: boolean
  groups: SettleGroupSummary[]
  modes?: SettleModeSummary[]
}
export interface SettleRequest {
  mode: SettleMode
}
export interface SettleResult {
  accepted: number
  refunded: number
  remaining: number
}

/** New error codes (§7.2). `count` comes in ErrorBody.count. */
export const CodePaidChoiceRequired = 'paid_choice_required'
export const CodeNotConnected = 'not_connected'
export const CodeUnsettledRedemptions = 'unsettled_redemptions'
export const CodeNotEnded = 'not_ended'

/** New user messages (§7.3). */
export const MsgIntegrations = 'integrations'
export const MsgRedemptions = 'redemptions'

/** Reward set rules (§5.4); the server checks them again. */
export const MaxRewardTitleLength = 45
export const MaxRewardPrefixLength = 30
export const MaxRewardPromptLength = 200
export const MaxRewards = 20
export const MaxRewardCost = 1_000_000_000
/** Most redemptions one settle request covers (SPEC). */
export const SettleLimit = 9_999
