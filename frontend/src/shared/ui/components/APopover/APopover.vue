<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { focusableIn } from '../../composables/focus'

const props = withDefaults(
  defineProps<{
    /** Accessible name of the popover panel. */
    label: string
    /** Preferred side and alignment; the panel flips and shifts to stay in the viewport. */
    placement?: 'bottom-start' | 'bottom-end' | 'top-start' | 'top-end'
    /** Panel width in px (narrowed to fit small screens). */
    width?: number
    /** A list to choose from: with no room on either side it covers the trigger, not scrolls. */
    cover?: boolean
    /**
     * Selector of an ancestor to stand to the left of, tops level, so that it stays in view (a bid
     * and the list of lots it goes to). Without room there, `placement` decides.
     */
    beside?: string
    /**
     * Teleport target. The panel floats above the page (never clipped by a scrolling or
     * overflow-hidden ancestor); point it inside a [data-theme] scope to inherit that theme.
     */
    to?: string
  }>(),
  { placement: 'bottom-start', width: 270, to: 'body' },
)

const open = defineModel<boolean>('open', { default: false })
const uid = useId()
const panelId = `a-popover-${uid}`
/**
 * The panel is teleported out of the trigger's subtree; `data-owner` names the root that owns
 * it, so focus inside the panel can still count as focus "in" the owner (useFocusRecovery).
 */
const ownerId = `a-popover-owner-${uid}`
const root = ref<HTMLElement>()
const panel = ref<HTMLElement>()

/** Gap between trigger and panel, and the minimum margin to the viewport edges (px). */
const gap = 8
const margin = 8

/** False until the panel has been measured and placed (it stays invisible until then). */
const placed = ref(false)
const position = ref<{ top: number; left: number; maxHeight: number; side: 'top' | 'bottom' }>({
  top: 0,
  left: 0,
  maxHeight: 0,
  side: 'bottom',
})

const triggerProps = computed(() => ({
  'aria-expanded': (open.value ? 'true' : 'false') as 'true' | 'false',
  'aria-controls': panelId,
  'aria-haspopup': 'dialog' as const,
}))

const panelStyle = computed(() => ({
  position: 'fixed' as const,
  top: `${position.value.top}px`,
  left: `${position.value.left}px`,
  width: `${props.width}px`,
  maxHeight: position.value.maxHeight > 0 ? `${position.value.maxHeight}px` : undefined,
  visibility: placed.value ? undefined : ('hidden' as const),
}))

function toggle() {
  open.value = !open.value
}

function triggerElement(): HTMLElement | null | undefined {
  return root.value?.querySelector<HTMLElement>(`[aria-controls="${panelId}"]`)
}

function close(restoreFocus = true) {
  if (!open.value) return
  open.value = false
  if (restoreFocus) triggerElement()?.focus()
}

/**
 * Places the panel next to the trigger with fixed coordinates: the preferred side if it fits,
 * else the side with more room; aligned to the trigger's start or end edge and shifted to stay
 * inside the viewport. Closes when the trigger has scrolled out of view.
 */
function reposition() {
  const anchor = root.value
  const el = panel.value
  if (!anchor || !el) return
  const rect = anchor.getBoundingClientRect()
  const vw = window.innerWidth
  const vh = window.innerHeight
  if (rect.bottom < 0 || rect.top > vh || rect.right < 0 || rect.left > vw) {
    close(false)
    return
  }
  const width = Math.min(props.width, vw - 2 * margin)
  // scrollHeight: the natural height even when an earlier placement capped it.
  const height = Math.max(el.offsetHeight, el.scrollHeight)
  const card = props.beside ? anchor.closest(props.beside)?.getBoundingClientRect() : undefined
  if (card && card.left - gap - margin >= width) {
    const most = vh - 2 * margin
    position.value = {
      top: Math.max(margin, Math.min(card.top, vh - margin - height)),
      left: card.left - gap - width,
      maxHeight: height > most ? most : 0,
      side: 'bottom',
    }
    placed.value = true
    return
  }
  const below = vh - rect.bottom - gap - margin
  const above = rect.top - gap - margin
  const preferTop = props.placement.startsWith('top')
  let side: 'top' | 'bottom' = preferTop ? 'top' : 'bottom'
  if (side === 'bottom' && height > below && above > below) side = 'top'
  else if (side === 'top' && height > above && below > above) side = 'bottom'
  const room = side === 'bottom' ? below : above
  const shown = Math.min(height, Math.max(room, 0))
  const top = side === 'bottom' ? rect.bottom + gap : rect.top - gap - shown
  const alignEnd = props.placement.endsWith('end')
  const wanted = alignEnd ? rect.right - width : rect.left
  const left = Math.min(Math.max(wanted, margin), vw - width - margin)
  if (props.cover && height > room) {
    const most = vh - 2 * margin
    position.value = {
      top: Math.max(margin, Math.min(side === 'bottom' ? top : margin, vh - margin - height)),
      left: Math.max(margin, left),
      maxHeight: height > most ? most : 0,
      side,
    }
    placed.value = true
    return
  }
  position.value = {
    top: Math.max(margin, top),
    left: Math.max(margin, left),
    maxHeight: height > room && room > 0 ? room : 0,
    side,
  }
  placed.value = true
}

function inside(target: EventTarget | null): boolean {
  const node = target as Node | null
  return Boolean(node && (root.value?.contains(node) || panel.value?.contains(node)))
}

function onDocumentPointer(event: PointerEvent) {
  if (!inside(event.target)) close(false)
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && open.value) {
    event.stopPropagation()
    close()
  }
}

/** The panel lives at the end of <body>: Tab past either end goes back to the trigger. */
function onPanelKeydown(event: KeyboardEvent) {
  onKeydown(event)
  if (event.key !== 'Tab' || !panel.value) return
  const items = focusableIn(panel.value)
  const first = items[0]
  const last = items[items.length - 1]
  const active = document.activeElement
  const leaving = event.shiftKey
    ? !first || active === first || active === panel.value
    : !last || active === last
  if (!leaving) return
  event.preventDefault()
  close()
}

let frame = 0
function onViewportChange(event: Event) {
  // Scrolling a list inside the panel does not move the trigger.
  if (event.type === 'scroll' && panel.value?.contains(event.target as Node | null)) return
  if (frame) return
  frame = requestAnimationFrame(() => {
    frame = 0
    if (open.value) reposition()
  })
}

function listen(on: boolean) {
  const method = on ? 'addEventListener' : 'removeEventListener'
  document[method]('pointerdown', onDocumentPointer as EventListener, true)
  // Capture: scrolling of any ancestor (the lot table, a dialog body) moves the trigger.
  window[method]('scroll', onViewportChange, true)
  window[method]('resize', onViewportChange)
}

/**
 * Moves focus into the panel once it can take it: the panel is `visibility: hidden` until it has
 * been placed, and browsers do not focus hidden elements, so wait for the render that shows it
 * (and one more frame if it is still hidden). Focus goes to the first focusable item, else the
 * panel itself.
 */
async function focusPanel() {
  await nextTick()
  const el = panel.value
  if (!open.value || !el) return
  if (getComputedStyle(el).visibility === 'hidden')
    await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()))
  if (!open.value || panel.value !== el) return
  ;(focusableIn(el)[0] ?? el).focus()
}

watch(open, async (isOpen) => {
  if (typeof document === 'undefined') return
  if (isOpen) {
    placed.value = false
    listen(true)
    await nextTick()
    if (!open.value) return // closed again before it rendered
    reposition()
    await focusPanel()
  } else {
    listen(false)
  }
})

onBeforeUnmount(() => {
  listen(false)
  if (frame) cancelAnimationFrame(frame)
})
</script>

<template>
  <span :id="ownerId" ref="root" class="a-popover" @keydown="onKeydown">
    <slot name="trigger" :toggle="toggle" :open="open" :trigger-props="triggerProps" />
    <Teleport :to="to" defer>
      <Transition name="a-popover">
        <div
          v-if="open"
          :id="panelId"
          ref="panel"
          class="a-popover__panel"
          :class="`a-popover__panel--${position.side}`"
          :style="panelStyle"
          role="dialog"
          :aria-label="label"
          :data-owner="ownerId"
          tabindex="-1"
          @keydown="onPanelKeydown"
        >
          <slot :close="close" />
        </div>
      </Transition>
    </Teleport>
  </span>
</template>

<style scoped>
/* Never wider than its place: a trigger with a long text can then shorten it. */
.a-popover {
  display: inline-flex;
  max-width: 100%;
}

.a-popover__panel {
  position: fixed;
  z-index: var(--z-popover);
  max-width: calc(100vw - 2 * var(--space-2));
  padding: var(--space-3);
  overflow-y: auto;
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-inner);
  background: var(--color-surface);
  color: var(--color-text);
  text-align: start;
  white-space: normal;
  box-shadow: var(--shadow-2);
}

.a-popover__panel:focus {
  outline: none;
}

.a-popover-enter-active,
.a-popover-leave-active {
  transition:
    opacity var(--duration-fast) var(--ease-out),
    transform var(--duration-fast) var(--ease-out);
}

.a-popover-enter-from.a-popover__panel--bottom,
.a-popover-leave-to.a-popover__panel--bottom {
  opacity: 0;
  transform: translateY(-4px);
}

.a-popover-enter-from.a-popover__panel--top,
.a-popover-leave-to.a-popover__panel--top {
  opacity: 0;
  transform: translateY(4px);
}
</style>
