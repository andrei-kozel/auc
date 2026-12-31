<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import type { IconName } from '../../icons/icons'
import { focusableIn, lockScroll, trapTab, unlockScroll } from '../../composables/focus'
import { isTopModal, setModalOpen } from '../../composables/openModals'
import { useKeyboardInset } from '../../composables/useKeyboardInset'
import AIcon from '../AIcon/AIcon.vue'
import AIconButton from '../AIconButton/AIconButton.vue'

const props = withDefaults(
  defineProps<{
    title: string
    description?: string
    /** Accessible name of the close button; omit to hide the button. */
    closeLabel?: string
    /** sm 440 · md 640 (split bid) · lg 800 */
    size?: 'sm' | 'md' | 'lg'
    /** center: dialog · end: side sheet from the right (viewer profile) */
    placement?: 'center' | 'end'
    icon?: IconName
    iconTone?: 'accent' | 'warning' | 'danger'
    /** Prevent closing on scrim click, Escape or the close button (e.g. while saving). */
    persistent?: boolean
    /** Selector inside the dialog to focus first; defaults to the first focusable element. */
    initialFocus?: string
    /** Teleport target. Point it inside a [data-theme] scope to inherit that theme. */
    to?: string
  }>(),
  {
    description: undefined,
    closeLabel: undefined,
    size: 'sm',
    placement: 'center',
    icon: undefined,
    iconTone: 'accent',
    initialFocus: undefined,
    to: 'body',
  },
)

const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ close: [] }>()

const uid = useId()
const titleId = `a-modal-${uid}-title`
const descId = `a-modal-${uid}-desc`
const root = ref<HTMLElement>()
const panel = ref<HTMLElement>()
/** The dialog stands in what the phone's keyboard leaves in view, its actions included. */
const keyboard = useKeyboardInset(root)
const keyboardStyle = computed(() =>
  keyboard.value
    ? { paddingTop: `${keyboard.value.top}px`, paddingBottom: `${keyboard.value.bottom}px` }
    : undefined,
)
// Less room than before: the field being typed in stays in view.
watch(
  keyboard,
  (inset) => {
    const active = document.activeElement
    if (inset && active && panel.value?.contains(active))
      active.scrollIntoView({ block: 'nearest' })
  },
  { flush: 'post' },
)
const layer = Symbol('a-modal')
let returnFocus: HTMLElement | null = null
/**
 * The element that opened the dialog, as `data-owner` on the panel (like APopover): focus in the
 * dialog still counts as focus on whatever list item opened it (useFocusRecovery). Opened from
 * inside another owned layer (a row's menu), the dialog belongs to that layer's owner.
 */
const ownerId = ref<string>()

function ownerOf(el: HTMLElement | null): string | undefined {
  if (!el || el === document.body || !el.isConnected) return undefined
  const layer = el.closest('[data-owner]')
  if (layer) return layer.getAttribute('data-owner') ?? undefined
  if (!el.id) el.id = `a-modal-owner-${uid}`
  return el.id
}
let locked = false

function inOtherDialog(el: Element | null): boolean {
  const dialog = el?.closest('[aria-modal="true"]')
  return !!dialog && dialog !== panel.value && !dialog.contains(returnFocus)
}

function close() {
  if (!open.value) return
  open.value = false
  emit('close')
}

/** The header close button: like Escape, it waits while the dialog is persistent. */
function onCloseButton() {
  if (!props.persistent) close()
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    if (!props.persistent) {
      event.stopPropagation()
      close()
    }
    return
  }
  if (panel.value) trapTab(event, panel.value)
}

function onScrim() {
  if (!props.persistent) close()
}

/*
 * A focused control that disappears or becomes disabled (the "Next" of a pager on its last page)
 * leaves the focus on the page, where neither Escape nor Tab reach this dialog: the focus goes to
 * the dialog itself. Checked a frame later, after whoever changed the content placed it.
 */
let observer: MutationObserver | undefined
let frame = 0

function keepFocus() {
  if (!open.value || !panel.value || !isTopModal(layer)) return
  const active = document.activeElement
  if (!active || active === document.body || active.matches(':disabled')) panel.value.focus()
}

function watchFocus(root: HTMLElement) {
  observer = new MutationObserver(() => {
    cancelAnimationFrame(frame)
    frame = requestAnimationFrame(keepFocus)
  })
  observer.observe(root, { subtree: true, childList: true, attributeFilter: ['disabled'] })
}

function unwatchFocus() {
  observer?.disconnect()
  observer = undefined
  cancelAnimationFrame(frame)
}

watch(
  open,
  async (isOpen) => {
    if (typeof document === 'undefined') return
    if (isOpen) {
      returnFocus = document.activeElement as HTMLElement | null
      ownerId.value = ownerOf(returnFocus)
      lockScroll()
      locked = true
      await nextTick()
      // Closed again before it rendered: the close branch already restored everything.
      if (!open.value) return
      const dialog = panel.value
      if (!dialog) return
      // The content placed the focus itself (a field asked for it): it stays there.
      if (dialog.contains(document.activeElement)) {
        watchFocus(dialog)
        return
      }
      const target =
        (props.initialFocus && dialog.querySelector<HTMLElement>(props.initialFocus)) ||
        focusableIn(dialog)[0] ||
        dialog
      target.focus()
      watchFocus(dialog)
    } else {
      unwatchFocus()
      if (locked) unlockScroll()
      locked = false
      // Another dialog that opened meanwhile keeps the focus.
      if (!inOtherDialog(document.activeElement)) returnFocus?.focus?.()
      returnFocus = null
    }
  },
  { immediate: true },
)

// Tell the toasts where this layer is while it is open (AToastRegion keeps clear of it).
watch(
  [open, () => props.placement],
  ([isOpen, placement]) => setModalOpen(layer, isOpen ? placement : undefined),
  { immediate: true },
)

onBeforeUnmount(() => {
  unwatchFocus()
  if (locked) unlockScroll()
  setModalOpen(layer, undefined)
})
</script>

<template>
  <Teleport :to="to" defer>
    <Transition name="a-modal">
      <div
        v-if="open"
        ref="root"
        class="a-modal"
        :class="[`a-modal--${placement}`, { 'a-modal--keyboard': keyboard }]"
        :style="keyboardStyle"
        @keydown="onKeydown"
        @click.self="onScrim"
      >
        <div
          ref="panel"
          class="a-modal__panel"
          :class="`a-modal__panel--${size}`"
          role="dialog"
          aria-modal="true"
          :data-owner="ownerId"
          :aria-labelledby="titleId"
          :aria-describedby="description ? descId : undefined"
          tabindex="-1"
        >
          <header class="a-modal__header">
            <span v-if="icon" class="a-modal__icon" :class="`a-modal__icon--${iconTone}`">
              <AIcon :name="icon" :size="18" />
            </span>
            <h2 :id="titleId" class="a-modal__title">{{ title }}</h2>
            <AIconButton
              v-if="closeLabel"
              icon="x"
              :label="closeLabel"
              variant="subtle"
              size="md"
              :soft-disabled="persistent"
              class="a-modal__close"
              data-test="modal-close"
              @click="onCloseButton"
            />
          </header>
          <p v-if="description" :id="descId" class="a-modal__description">{{ description }}</p>
          <div class="a-modal__body a-scroll"><slot :close="close" /></div>
          <footer v-if="$slots['footer']" class="a-modal__footer">
            <slot name="footer" :close="close" />
          </footer>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.a-modal {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-6);
  background: var(--color-scrim);
}

.a-modal--end {
  justify-content: flex-end;
  align-items: stretch;
  padding: 0;
}

.a-modal__panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-3-5);
  width: 100%;
  max-height: 100%;
  /* Only the body scrolls: the title and the actions stay in view. */
  overflow: hidden;
  padding: var(--space-6);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  color: var(--color-text);
  box-shadow: var(--shadow-2);
}

.a-modal__panel:focus {
  outline: none;
}

.a-modal__panel--sm {
  max-width: 440px;
}

.a-modal__panel--md {
  max-width: 640px;
}

.a-modal__panel--lg {
  max-width: 800px;
}

.a-modal--end .a-modal__panel {
  max-width: 420px;
  border-radius: var(--radius-xl) 0 0 var(--radius-xl);
}

.a-modal__header {
  display: flex;
  align-items: center;
  gap: var(--space-2-5);
}

.a-modal__icon {
  display: flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: var(--space-10);
  height: var(--space-10);
  border-radius: var(--radius-pill);
  background: var(--color-accent-soft);
  color: var(--color-accent-fg);
}

.a-modal__icon--warning {
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.a-modal__icon--danger {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

.a-modal__title {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-4xl);
  font-weight: var(--font-weight-medium);
}

.a-modal__description {
  font-size: var(--font-size-base);
  color: var(--color-text-2);
}

/* A lot's name in a title can be one long word. */
.a-modal__title,
.a-modal__description {
  overflow-wrap: anywhere;
}

.a-modal__header,
.a-modal__description,
.a-modal__footer {
  flex: none;
}

.a-modal__body {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: var(--space-3-5);
  min-height: 0;
  /*
   * Room for focus rings (a scroll box clips them) and a gutter in the panel's padding for a
   * thin scrollbar, so it sits inside the dialog instead of on its rounded edge.
   */
  margin: calc(-1 * var(--space-1)) calc(-1 * var(--space-4)) calc(-1 * var(--space-1))
    calc(-1 * var(--space-1));
  padding: var(--space-1) var(--space-1-5) var(--space-1) var(--space-1);
}

.a-modal__footer {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--space-2);
  margin-top: var(--space-1);
}

.a-modal-enter-active,
.a-modal-leave-active {
  transition: opacity var(--duration-base) var(--ease-standard);
}

.a-modal-enter-active .a-modal__panel,
.a-modal-leave-active .a-modal__panel {
  transition: transform var(--duration-base) var(--ease-standard);
}

.a-modal-enter-from,
.a-modal-leave-to {
  opacity: 0;
}

.a-modal-enter-from .a-modal__panel,
.a-modal-leave-to .a-modal__panel {
  transform: translateY(8px) scale(0.98);
}

.a-modal--end.a-modal-enter-from .a-modal__panel,
.a-modal--end.a-modal-leave-to .a-modal__panel {
  transform: translateX(24px);
}

@media (max-width: 640px) {
  .a-modal--center {
    align-items: flex-end;
    padding: 0;
  }

  .a-modal--center .a-modal__panel {
    /* 100%: what the keyboard leaves (the padding of the layer). */
    max-height: min(92dvh, 100%);
    border-radius: var(--radius-xl) var(--radius-xl) 0 0;
  }

  /* While typing, the room goes to the fields and the actions. */
  .a-modal--keyboard .a-modal__panel {
    gap: var(--space-2-5);
    padding-block: var(--space-4);
  }

  .a-modal--keyboard .a-modal__description {
    display: none;
  }
}
</style>
