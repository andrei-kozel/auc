/**
 * The reward set as the editor holds it (M3-02, m3-design §5.4), its validation and the PUT
 * body. The server checks everything again; this only explains problems before Save.
 */
import {
  MaxRewardCost,
  MaxRewardPrefixLength,
  MaxRewardPromptLength,
  MaxRewardTitleLength,
  MaxRewards,
  type TwitchReward,
  type TwitchRewards,
  type TwitchRewardsWrite,
} from '@/shared/api/contract'

/** Twitch purple: the decided default colour (§11, decision 6). */
export const defaultRewardColor = '#9147FF'

export interface RewardRow {
  /** Stable key for the list (not sent). */
  key: number
  /** As typed. */
  cost: string
  /** `#RRGGBB`. */
  color: string
}

export interface RewardDraft {
  prefix: string
  inputRequired: boolean
  prompt: string
  bindToTimer: boolean
  rows: RewardRow[]
}

/** An i18n key and its parameters. */
export interface Problem {
  key: string
  params?: Record<string, unknown>
}

export interface RowProblems {
  cost?: Problem
  title?: Problem
}

export interface DraftProblems {
  prefix?: Problem
  prompt?: Problem
  rows: Record<number, RowProblems>
  /** Too many rewards (the add button also stops at the limit). */
  set?: Problem
  ok: boolean
}

/**
 * Characters the server refuses in the prefix (`auction.CleanText`): control characters (Unicode
 * Cc: C0, DEL, C1) and bidi embeddings, overrides and isolates (review L33).
 */
const prefixRefused = /[\p{Cc}\u202a-\u202e\u2066-\u2069]/u
/** In the prompt the server refuses only C0 and DEL (`validateSet`). */
function promptRefused(text: string): boolean {
  for (const char of text) {
    const code = char.codePointAt(0) ?? 0
    if (code < 0x20 || code === 0x7f) return true
  }
  return false
}
/** Invisible format characters (Cf): a prefix of only these is empty to the server. */
const formatChars = /\p{Cf}/gu

/** Characters as the server counts them (runes / code points). */
export function runeLength(text: string): number {
  return [...text].length
}

/**
 * Whole points 1..10⁹ from what was typed, else null. Spaces and `_` may group digits anywhere;
 * `,` `.` `'` only as a thousands separator (one kind, groups of three), so "1.5" or "1,5" is
 * refused rather than read as 15 (review N2).
 */
export function parseCost(text: string): number | null {
  const compact = text.replace(/[\s\u00a0\u202f_]/g, '')
  const grouped = /^\d{1,3}([,.'\u2019])\d{3}(?:\1\d{3})*$/.test(compact)
  const digits = grouped ? compact.replace(/[,.'\u2019]/g, '') : compact
  if (!/^\d+$/.test(digits)) return null
  const value = Number(digits)
  return Number.isSafeInteger(value) && value >= 1 && value <= MaxRewardCost ? value : null
}

/** The title Twitch shows: prefix + " " + cost in plain digits. */
export function titleOf(prefix: string, cost: number | string): string {
  return `${prefix.trim()} ${cost}`
}

export function isColor(value: string): boolean {
  return /^#[0-9a-f]{6}$/i.test(value)
}

/**
 * The cost of an added row: twice the largest (100 for none), at most MaxRewardCost; when that is
 * taken too, the largest free cost below it (review L33).
 */
export function nextCost(rows: readonly RewardRow[]): number {
  const costs = new Set(rows.map((r) => parseCost(r.cost) ?? 0))
  const largest = Math.max(0, ...costs)
  let next = largest > 0 ? Math.min(largest * 2, MaxRewardCost) : 100
  while (costs.has(next) && next > 1) next -= 1
  return next
}

let nextKey = 1
export function newRow(cost = '', color = defaultRewardColor): RewardRow {
  return { key: nextKey++, cost, color }
}

/** Rewards that belong to the set (a retiring reward was removed and is only waiting). */
export function activeRewards(rewards: TwitchRewards | null | undefined): TwitchReward[] {
  return (rewards?.rewards ?? []).filter((r) => r.state !== 'retiring')
}

export function retiringRewards(rewards: TwitchRewards | null | undefined): TwitchReward[] {
  return (rewards?.rewards ?? []).filter((r) => r.state === 'retiring')
}

export function draftFrom(rewards: TwitchRewards): RewardDraft {
  return {
    prefix: rewards.prefix,
    inputRequired: rewards.inputRequired,
    prompt: rewards.prompt,
    bindToTimer: rewards.bindToTimer,
    rows: activeRewards(rewards).map((r) => newRow(String(r.cost), r.color.toUpperCase())),
  }
}

/** The draft without the list keys, for "has anything changed" comparisons. */
export function draftShape(draft: RewardDraft) {
  return {
    prefix: draft.prefix,
    inputRequired: draft.inputRequired,
    prompt: draft.prompt,
    bindToTimer: draft.bindToTimer,
    rows: draft.rows.map((r) => [parseCost(r.cost) ?? r.cost, r.color.toUpperCase()]),
  }
}

export function validateDraft(draft: RewardDraft): DraftProblems {
  const problems: DraftProblems = { rows: {}, ok: true }
  const prefix = draft.prefix.trim()
  if (prefixRefused.test(prefix)) problems.prefix = { key: 'twitchRewards.invalidChars' }
  else if (!prefix.replace(formatChars, '').trim())
    problems.prefix = { key: 'twitchRewards.prefixRequired' }
  else if (runeLength(prefix) > MaxRewardPrefixLength)
    problems.prefix = { key: 'twitchRewards.tooLong', params: { max: MaxRewardPrefixLength } }

  const prompt = draft.prompt.trim()
  if (promptRefused(prompt)) problems.prompt = { key: 'twitchRewards.invalidChars' }
  else if (draft.inputRequired && !prompt) problems.prompt = { key: 'twitchRewards.promptRequired' }
  else if (runeLength(prompt) > MaxRewardPromptLength)
    problems.prompt = { key: 'twitchRewards.tooLong', params: { max: MaxRewardPromptLength } }

  if (draft.rows.length > MaxRewards)
    problems.set = { key: 'twitchRewards.maxRewards', params: { max: MaxRewards } }

  const seen = new Map<number, number>()
  for (const row of draft.rows) {
    const cost = parseCost(row.cost)
    const rowProblems: RowProblems = {}
    if (cost === null)
      rowProblems.cost = { key: 'twitchRewards.costInvalid', params: { max: MaxRewardCost } }
    else {
      const first = seen.get(cost)
      if (first !== undefined) {
        rowProblems.cost = { key: 'twitchRewards.costDuplicate' }
        problems.rows[first] = {
          ...problems.rows[first],
          cost: { key: 'twitchRewards.costDuplicate' },
        }
      } else seen.set(cost, row.key)
      if (prefix && runeLength(titleOf(prefix, cost)) > MaxRewardTitleLength)
        rowProblems.title = {
          key: 'twitchRewards.titleTooLong',
          params: { max: MaxRewardTitleLength },
        }
    }
    if (rowProblems.cost || rowProblems.title)
      problems.rows[row.key] = { ...problems.rows[row.key], ...rowProblems }
  }
  problems.ok =
    !problems.prefix &&
    !problems.prompt &&
    !problems.set &&
    draft.rows.length > 0 &&
    Object.keys(problems.rows).length === 0
  return problems
}

/** The PUT body; call only for a valid draft. */
export function toWrite(version: number, draft: RewardDraft): TwitchRewardsWrite {
  return {
    version,
    prefix: draft.prefix.trim(),
    inputRequired: draft.inputRequired,
    prompt: draft.prompt.trim(),
    bindToTimer: draft.bindToTimer,
    rewards: draft.rows.map((row) => ({
      cost: parseCost(row.cost) ?? 0,
      color: row.color.toUpperCase(),
    })),
  }
}
