/**
 * The state of the event log panel (M4-04): pages loaded so far, the filters, and a refresh of
 * the newest page when the auction moves on. Every request carries a generation: a page that
 * answers after the filters changed is dropped.
 */
import { ref, shallowRef, type Ref } from 'vue'
import type { EventLog, LogEntry, LogLot } from '@/shared/api/generated/dto'
import { fetchLog, type LogQuery } from './api'

export function useEventLog(auctionId: Ref<string | undefined>) {
  const items = shallowRef<LogEntry[]>([])
  const people = shallowRef<Record<string, string>>({})
  const lots = shallowRef<Record<string, LogLot>>({})
  const nextBefore = ref<number | undefined>()
  const loading = ref(false)
  const failed = ref<unknown>(null)
  /** Filters: '' = everyone; categories empty = all. */
  const actor = ref('')
  const categories = ref<string[]>([])
  let gen = 0
  let refreshing = false
  let pendingRefresh = false
  let refreshToken = 0
  /** An undo or rollback may have changed the flags of entries on any loaded page. */
  let flagsStale = false
  /** The running refresh covers every loaded page for that. */
  let refreshingFlags = false

  function query(extra: LogQuery = {}): LogQuery {
    return { actor: actor.value || undefined, categories: categories.value, ...extra }
  }

  function absorb(page: EventLog) {
    people.value = { ...people.value, ...page.people }
    lots.value = { ...lots.value, ...page.lots }
  }

  function flushPendingRefresh() {
    if (!pendingRefresh || loading.value || refreshing) return
    pendingRefresh = false
    void refreshNewest()
  }

  /** Loads the newest page, replacing everything (open, filter change, retry). */
  async function reload() {
    const id = auctionId.value
    const mine = ++gen
    pendingRefresh = false
    refreshing = false
    flagsStale = false
    if (!id) return
    loading.value = true
    failed.value = null
    try {
      const page = await fetchLog(id, query())
      if (mine !== gen) return
      items.value = page.items
      people.value = page.people
      lots.value = page.lots
      nextBefore.value = page.nextBefore
    } catch (error) {
      if (mine === gen) failed.value = error
    } finally {
      if (mine === gen) {
        loading.value = false
        flushPendingRefresh()
      }
    }
  }

  /** Appends the next older page. */
  async function loadMore() {
    const id = auctionId.value
    const before = nextBefore.value
    if (!id || !before || loading.value) return
    const mine = gen
    if (refreshing) {
      // Discard any overlapping refresh so it cannot overwrite the updated pagination cursor;
      // run a fresh refresh once this older page settles.
      refreshToken++
      refreshing = false
      pendingRefresh = true
      flagsStale ||= refreshingFlags
    }
    loading.value = true
    failed.value = null
    try {
      const page = await fetchLog(id, query({ before }))
      if (mine !== gen) return
      absorb(page)
      const last = items.value[items.value.length - 1]?.seq ?? Infinity
      items.value = [...items.value, ...page.items.filter((it) => it.seq < last)]
      nextBefore.value = page.nextBefore
    } catch (error) {
      if (mine === gen) failed.value = error
    } finally {
      if (mine === gen) {
        loading.value = false
        flushPendingRefresh()
      }
    }
  }

  /**
   * Fetches the newest page again after the auction changed: new entries go on top and the
   * entries it covers are replaced (an undo marks earlier ones undone). If more happened than
   * one page holds, the list starts over from that page. `flags`: something was undone or rolled
   * back, which may mark entries of any age, so the older pages loaded are fetched again too.
   */
  async function refreshNewest(flags = false) {
    flagsStale ||= flags
    const id = auctionId.value
    if (!id) return
    if (loading.value || refreshing) {
      pendingRefresh = true
      return
    }
    const mine = gen
    const token = ++refreshToken
    refreshing = true
    const allPages = flagsStale
    refreshingFlags = allPages
    flagsStale = false
    try {
      const page = await fetchLog(id, query())
      if (mine !== gen || token !== refreshToken || page.items.length === 0) return
      const oldest = page.items[page.items.length - 1]!.seq
      const newestKnown = items.value[0]?.seq ?? 0
      // The whole log fits the page, or the page does not reach what is loaded (a gap may
      // lie between): take the page as it is.
      if (!page.nextBefore || oldest > newestKnown) {
        absorb(page)
        items.value = page.items
        nextBefore.value = page.nextBefore
        return
      }
      if (allPages) {
        const pages = [page]
        const oldestKnown = items.value[items.value.length - 1]!.seq
        let before: number | undefined = page.nextBefore
        while (before && before > oldestKnown) {
          const older = await fetchLog(id, query({ before }))
          if (mine !== gen || token !== refreshToken) return
          pages.push(older)
          before = older.nextBefore
        }
        pages.forEach(absorb)
        items.value = pages.flatMap((p) => p.items)
        nextBefore.value = before
        return
      }
      absorb(page)
      items.value = [...page.items, ...items.value.filter((it) => it.seq < oldest)]
    } catch {
      // A missed refresh is caught up by the next one, or by reopening the log.
      if (mine === gen && token === refreshToken) flagsStale ||= allPages
    } finally {
      if (mine === gen && token === refreshToken) {
        refreshing = false
        flushPendingRefresh()
      }
    }
  }

  return {
    items,
    people,
    lots,
    nextBefore,
    loading,
    failed,
    actor,
    categories,
    reload,
    loadMore,
    refreshNewest,
  }
}
