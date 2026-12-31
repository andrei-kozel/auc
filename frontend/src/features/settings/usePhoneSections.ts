import { computed, getCurrentScope, nextTick, onScopeDispose, readonly, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { breakpoints } from '@/shared/ui'

/** Below this width settings are a list of sections with one of them open at a time (UX-29). */
export const phoneQuery = `(max-width: ${breakpoints.md - 1}px)`

/** Follows the window's width; without `matchMedia` (old browsers, tests) it is not a phone. */
function usePhone() {
  const media = typeof window !== 'undefined' ? window.matchMedia?.(phoneQuery) : undefined
  const phone = ref(media?.matches ?? false)
  const onChange = (event: MediaQueryListEvent) => (phone.value = event.matches)
  media?.addEventListener?.('change', onChange)
  if (getCurrentScope()) onScopeDispose(() => media?.removeEventListener?.('change', onChange))
  return readonly(phone)
}

/** Marks a history entry that was put on top of the list by `putListBelow`. */
const marker = 'settingsListBelow'

/** Whether the browser's Back leads from the open section to the list. */
function listBelow(path: string): boolean {
  const state = window.history.state as Record<string, unknown> | null
  const back = state?.back
  return Boolean(state?.[marker]) || (typeof back === 'string' && back.split('?')[0] === path)
}

/**
 * A link that opens a section straight away (the way back from Twitch, a bookmark) has no list to
 * go back to: this puts one under it, so that Back works as if the section was picked there.
 * Not two router navigations: they would race with the one that takes the result of the Twitch
 * login out of the address (useIntegrationsApp). The router reads the entry's state from the
 * browser, so it needs to know nothing about this.
 */
function putListBelow(path: string) {
  const { history, location } = window
  const state = (history.state ?? {}) as Record<string, unknown>
  const full = location.pathname + location.search + location.hash
  const position = typeof state.position === 'number' ? state.position : 0
  history.replaceState({ ...state, current: path, forward: full }, '', path)
  history.pushState(
    { ...state, back: path, current: full, forward: null, position: position + 1, [marker]: true },
    '',
    full,
  )
}

/**
 * Settings on a phone: `/settings` is the list, `/settings#timer` the open section, so links,
 * reloads and the browser's Back work by themselves. The sections stay mounted (`shown` only
 * hides them), so nothing typed is lost on the way.
 */
export function usePhoneSections(ids: () => readonly string[]) {
  const route = useRoute()
  const router = useRouter()
  const phone = usePhone()

  const linked = computed(() => ids().find((id) => `#${id}` === route.hash) ?? null)
  /** The open section on a phone; null: the list, or not a phone. */
  const section = computed(() => (phone.value ? linked.value : null))
  const listed = computed(() => phone.value && section.value === null)
  const shown = (id: string) => !phone.value || section.value === id

  watch(
    section,
    (id) => {
      if (id && !listBelow(route.path)) putListBelow(route.path)
    },
    { immediate: true, flush: 'post' },
  )

  let listScroll = 0
  watch(section, (_id, was) => {
    // Before the page changes: afterwards the browser may have moved it already.
    if (!was) listScroll = window.scrollY
  })
  watch(
    section,
    async (id, was) => {
      if (!phone.value) return
      await nextTick()
      if (id) {
        window.scrollTo(0, 0)
        const heading = document.getElementById(`settings-${id}`)
        if (!heading) return
        heading.tabIndex = -1
        heading.focus({ preventScroll: true })
      } else {
        window.scrollTo(0, listScroll)
        document
          .querySelector<HTMLElement>(`[data-section="${was}"]`)
          ?.focus({ preventScroll: true })
      }
    },
    { flush: 'post' },
  )

  function open(id: string) {
    void router.push({ hash: `#${id}` })
  }

  function toList() {
    if (listBelow(route.path)) router.back()
    else void router.replace({ hash: '' })
  }

  return { phone, section, linked, listed, shown, open, toList }
}
