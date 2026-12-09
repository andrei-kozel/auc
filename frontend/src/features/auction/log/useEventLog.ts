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
   * one page holds, the list starts over from that page.
   */
  async function refreshNewest() {
    const id = auctionId.value
    if (!id) return
    if (loading.value || refreshing) {
      pendingRefresh = true
      return
    }
    const mine = gen
    const token = ++refreshToken
    refreshing = true
    try {
      const page = await fetchLog(id, query())
      if (mine !== gen || token !== refreshToken || page.items.length === 0) return
      absorb(page)
      const oldest = page.items[page.items.length - 1]!.seq
      const newestKnown = items.value[0]?.seq ?? 0
      // The whole log fits the page, or the page does not reach what is loaded (a gap may
      // lie between): take the page as it is.
      if (!page.nextBefore || oldest > newestKnown) {
        items.value = page.items
        nextBefore.value = page.nextBefore
        return
      }
      items.value = [...page.items, ...items.value.filter((it) => it.seq < oldest)]
    } catch {
      // A missed refresh is caught up by the next one, or by reopening the log.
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
