import { reactive, watch } from 'vue'
import type { Bid, BidCheck } from '@/shared/api/contract'
import { aiApi } from './api'

const keyOf = (kind: string, hash: string) => `${kind}|${hash}`

/** The rules a result was judged by: those of the title's own type (m6-design §3). */
function judgedBy(check: BidCheck | undefined): { kind: string; hash: string } | undefined {
  if (check?.state !== 'done' || check.route === 'links') return undefined
  return check.item && check.rulesHash
    ? { kind: check.item.type, hash: check.rulesHash }
    : undefined
}

/**
 * Which queued bids were checked by rules that have changed since ("Older rules", M6-07). For
 * the streamer (`enabled`): a type's rules are read once, and again only when a result names
 * rules not seen before, since those may be newer than ours. A failed read marks nothing.
 */
export function useOlderRules(bids: () => readonly Bid[], enabled: () => boolean) {
  /** Current hash per type. */
  const current = reactive(new Map<string, string>())
  /** Results compared with rules read after they arrived: only these are ever marked. */
  const compared = reactive(new Set<string>())
  const asked = new Set<string>()

  async function read(kind: string, hashes: string[]) {
    try {
      const { hash } = await aiApi.rules(kind)
      current.set(kind, hash)
      for (const h of hashes) compared.add(keyOf(kind, h))
    } catch {
      // Without the rules nothing is marked; the check itself is complete.
    }
  }

  watch(
    () => {
      if (!enabled()) return []
      const found = new Set<string>()
      for (const bid of bids()) {
        const by = judgedBy(bid.check)
        if (by) found.add(keyOf(by.kind, by.hash))
      }
      return [...found]
    },
    (found) => {
      const unknown = new Map<string, string[]>()
      for (const key of found) {
        const [kind = '', hash = ''] = key.split('|')
        if (asked.has(key) || current.get(kind) === hash) continue
        asked.add(key)
        unknown.set(kind, [...(unknown.get(kind) ?? []), hash])
      }
      for (const [kind, hashes] of unknown) void read(kind, hashes)
    },
    { immediate: true },
  )

  function isOlder(bid: Bid): boolean {
    const by = judgedBy(bid.check)
    if (!by || !compared.has(keyOf(by.kind, by.hash))) return false
    return current.get(by.kind) !== by.hash
  }

  return { isOlder }
}
