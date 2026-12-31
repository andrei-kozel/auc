import { computed, nextTick, ref, watch } from 'vue'

/** Rows a list of the dashboard shows at first, and how many more each "Show more" adds. */
export const firstRows = 10
export const moreRows = 20

/**
 * The first rows of a long list, so one list does not make the page many screens long (UX-24).
 * `showMore` adds rows and moves the focus to the first new one: the button may be gone, and the
 * new rows are what the reader asked for. A row takes the focus with `tabindex="-1"`. The count
 * starts over whenever `reset` changes (another filter or sort).
 */
export function useShowMore<T>(items: () => readonly T[], reset: () => unknown) {
  const limit = ref(firstRows)
  watch(reset, () => (limit.value = firstRows))
  const visible = computed(() => items().slice(0, limit.value))
  const hidden = computed(() => items().length > limit.value)

  async function showMore(list: HTMLElement | null) {
    const first = visible.value.length
    limit.value = first + moreRows
    await nextTick()
    const row = list?.children[first]
    if (row instanceof HTMLElement) row.focus()
  }

  return { visible, hidden, showMore }
}
