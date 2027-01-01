import { computed, reactive } from 'vue'

export type ModalPlacement = 'center' | 'end' | 'start'

/** Open AModal instances by id: what other layers (the toasts) need to stay clear of. */
const open = reactive(new Map<symbol, ModalPlacement>())

/** AModal reports itself while open; `undefined` removes it. */
export function setModalOpen(id: symbol, placement: ModalPlacement | undefined) {
  if (placement) open.set(id, placement)
  else open.delete(id)
}

/** The dialog opened last: the one that holds the focus and answers Escape. */
export function isTopModal(id: symbol): boolean {
  return [...open.keys()].pop() === id
}

/**
 * Only side sheets are open (no centred dialog, which is a bottom sheet on phones). On a phone the
 * side sheet fills the screen and has its close button top right, so toasts move to the bottom.
 */
export const onlySheetsOpen = computed(() => {
  const placements = [...open.values()]
  return placements.includes('end') && !placements.includes('center')
})
