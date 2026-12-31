/**
 * Display arithmetic over a LiveAuction (M1 design §2.2, §7.2–7.3). Nothing here is
 * authoritative: totals and effective amounts come from the server; this only sums, sorts,
 * filters and formats them for the board.
 */
import type { Bid, Lot, QueueSort, LotSort } from '@/shared/api/contract'
import type { LiveAuction } from './ops'

export function orderedLots(live: LiveAuction): Lot[] {
  const result: Lot[] = []
  for (const id of live.lotOrder) {
    const lot = live.lots[id]
    if (lot) result.push(lot)
  }
  return result
}

export function totalAmount(lots: readonly Lot[]): number {
  return lots.reduce((sum, lot) => sum + lot.total, 0)
}

export function sumEffective(lots: readonly Lot[]): number {
  return lots.reduce((sum, lot) => sum + Math.max(0, lot.effective), 0)
}

/** Winning chance in percent (unrounded), or null when nothing has an amount ("—"). */
export function chanceOf(lot: Lot, sum: number): number | null {
  if (sum <= 0) return null
  return (Math.max(0, lot.effective) / sum) * 100
}

/** The unique lot with the strictly highest effective amount > 0, else "". */
export function leaderOf(lots: readonly Lot[]): string {
  let best = 0
  let leader = ''
  let tie = false
  for (const lot of lots) {
    if (lot.effective > best) {
      best = lot.effective
      leader = lot.id
      tie = false
    } else if (lot.effective === best && best > 0) {
      tie = true
    }
  }
  return tie ? '' : leader
}

/** Lots sharing the highest effective amount (> 0); several on a tie. */
export function topLots(lots: readonly Lot[]): Lot[] {
  const max = lots.reduce((m, lot) => Math.max(m, lot.effective), 0)
  if (max <= 0) return []
  return lots.filter((lot) => lot.effective === max)
}

/** Bid records in the auction (lots + queue), the number the 10,000-bid limit counts. */
export function bidCount(live: LiveAuction): number {
  let count = live.pending.length
  for (const id of live.lotOrder) count += live.lots[id]?.bids.length ?? 0
  return count
}

export interface Contributor {
  participantId: string
  nickname: string
  /**
   * Σ of the person's bids; undefined when any of them came without an amount (a viewer without
   * View amounts, m4-design §6.3), so a masked sum is never shown as a partial one or 0.
   */
  amount: number | undefined
  bids: number
  /** The streamer or a moderator, who added cost by hand. */
  staff: boolean
}

const contributorCache = new WeakMap<Lot, Contributor[]>()

/**
 * What the key trims: Go's `unicode.IsSpace` plus U+FEFF, exactly as the Go `LotNameKey` does
 * (`strings.TrimFunc(name, unicode.IsSpace || U+FEFF)`). JS `trim()` alone would miss U+0085.
 */
const keySpaceClass =
  '[\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000\\ufeff]'
const keySpace = new RegExp(`^${keySpaceClass}+|${keySpaceClass}+$`, 'g')

/**
 * Trimmed, lower-cased name: the key for exact-name matches. The twin of the Go `LotNameKey`
 * (m3-design §2.1; shared vectors in backend/internal/auction/testdata/namekey.json), so the
 * "To {lot}" button and the server's auto-add agree: the same trimmed characters, and
 * per-character lower-casing like Go's `strings.ToLower` (no locale, no context: "Σ" is always
 * "σ"; "İ" is "i").
 */
export function nameKey(name: string | undefined): string {
  const trimmed = (name ?? '').replace(keySpace, '')
  let key = ''
  for (const char of trimmed) key += char === '\u0130' ? 'i' : char.toLowerCase()
  return key
}

/** Per-person sums of a lot's bids, largest first. Cached per lot object (lots are immutable). */
export function contributorsOf(lot: Lot): Contributor[] {
  let cached = contributorCache.get(lot)
  if (!cached) {
    cached = computeContributors(lot)
    contributorCache.set(lot, cached)
  }
  return cached
}

function computeContributors(lot: Lot): Contributor[] {
  const byId = new Map<string, Contributor>()
  for (const b of lot.bids) {
    const key = b.participantId || `nick:${b.nickname}`
    const entry = byId.get(key)
    if (entry) {
      entry.amount =
        entry.amount === undefined || b.amount === undefined ? undefined : entry.amount + b.amount
      entry.bids += 1
      entry.nickname = b.nickname
    } else {
      byId.set(key, {
        participantId: key,
        nickname: b.nickname,
        amount: b.amount,
        bids: 1,
        staff: Boolean(b.staff),
      })
    }
  }
  // Largest sum first when every sum is known; otherwise (masked) most bids first. One key for
  // the whole list keeps the comparator a strict weak order. The sort is stable, so ties keep
  // the order of the first bid.
  const list = [...byId.values()]
  const allKnown = list.every((c) => c.amount !== undefined)
  return list.sort((a, b) => (allKnown ? b.amount! - a.amount! : b.bids - a.bids))
}

export interface VisibleLotsOptions {
  search?: string
  pinning?: boolean
  lotSort?: LotSort | string
  /** Lots shown even if the search does not match (e.g. a rename in progress). */
  keep?: ReadonlySet<string>
}

/**
 * Matches a lot against the search box: `#12` (or `12`) finds lot number 12; anything else
 * is a case-insensitive substring of the name.
 */
export function matchesSearch(lot: Lot, search: string): boolean {
  const query = search.trim().toLocaleLowerCase()
  if (!query) return true
  const number = /^#?(\d+)$/.exec(query)
  if (number && lot.number === Number(number[1])) return true
  if (query.startsWith('#') && number) return false
  return lot.name.toLocaleLowerCase().includes(query)
}

/**
 * Lots as the table shows them: filtered by search, sorted by `lotSort` (amount = effective
 * desc, ties by number; number = ascending) and pinned first when pinning is on.
 */
export function visibleLots(lots: readonly Lot[], options: VisibleLotsOptions = {}): Lot[] {
  const filtered = options.search
    ? lots.filter(
        (lot) => matchesSearch(lot, options.search ?? '') || options.keep?.has(lot.id) === true,
      )
    : [...lots]
  const byNumber = (a: Lot, b: Lot) => a.number - b.number
  const byAmount = (a: Lot, b: Lot) => b.effective - a.effective || byNumber(a, b)
  const base = options.lotSort === 'number' ? byNumber : byAmount
  const pinFirst = options.pinning ?? true
  return filtered.sort((a, b) => {
    if (pinFirst && a.pinned !== b.pinned) return a.pinned ? -1 : 1
    return base(a, b)
  })
}

/** The queue in display order; `oldest` is the server's arrival order. */
export function sortedPending(pending: readonly Bid[], sort: QueueSort | string = 'oldest'): Bid[] {
  const indexed = pending.map((bid, index) => ({ bid, index }))
  const amount = (b: Bid) => b.amount ?? 0
  switch (sort) {
    case 'newest':
      return [...pending].reverse()
    case 'lowest':
      indexed.sort((a, b) => amount(a.bid) - amount(b.bid) || a.index - b.index)
      return indexed.map((x) => x.bid)
    case 'highest':
      indexed.sort((a, b) => amount(b.bid) - amount(a.bid) || a.index - b.index)
      return indexed.map((x) => x.bid)
    default:
      return [...pending]
  }
}

/** A lot whose name equals the text (trimmed, case-insensitive), for the "To {lot}" button. */
export function exactLotMatch(lots: readonly Lot[], text: string | undefined): Lot | undefined {
  const needle = nameKey(text)
  if (!needle) return undefined
  return lots.find((lot) => nameKey(lot.name) === needle)
}

/** The lot table as a save (client-side `TableOf`, §8.3): totals only, no bid records. */
export function tableOf(lots: readonly Lot[]) {
  return lots.map((lot) => {
    const saved: {
      name: string
      amount: number
      type?: string
      links?: Lot['links']
      pinned?: boolean
      lockedBp?: number
    } = { name: lot.name, amount: lot.total }
    if (lot.type) saved.type = lot.type
    if (lot.links?.length) saved.links = lot.links
    if (lot.pinned) saved.pinned = true
    if (lot.lockedBp !== undefined) saved.lockedBp = lot.lockedBp
    return saved
  })
}
