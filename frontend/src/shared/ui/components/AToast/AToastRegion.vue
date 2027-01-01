<script setup lang="ts">
import { onlySheetsOpen } from '../../composables/openModals'
import AToast from './AToast.vue'
import { useToast } from './useToast'

withDefaults(
  defineProps<{
    /** Accessible name of the dismiss buttons (i18n). */
    dismissLabel?: string
    /** Accessible name of the region, e.g. "Notifications". */
    label?: string
  }>(),
  { dismissLabel: undefined, label: undefined },
)

const { toasts, dismiss, pause, resume } = useToast()

function onAction(toast: { id: number; onAction?: () => void }) {
  toast.onAction?.()
  close(toast.id)
}

function close(id: number) {
  holds.delete(id)
  dismiss(id)
}

/** Why each toast is paused: the pointer is over it and/or focus is inside it. */
const holds = new Map<number, { hover: boolean; focus: boolean }>()

/** Pauses while hovered or focused; resumes only when neither is true any more. */
function hold(id: number, reason: 'hover' | 'focus', on: boolean) {
  const state = holds.get(id) ?? { hover: false, focus: false }
  state[reason] = on
  if (state.hover || state.focus) {
    holds.set(id, state)
    pause(id)
  } else {
    holds.delete(id)
    resume(id)
  }
}

/** Hover pauses only for a mouse: a tap has no matching leave, so it would pause for good. */
function onPointer(id: number, event: PointerEvent, on: boolean) {
  if (event.pointerType === 'mouse') hold(id, 'hover', on)
}

function onFocusOut(id: number, event: FocusEvent) {
  const toast = event.currentTarget as HTMLElement | null
  // Focus moving between the toast's own buttons keeps it paused.
  if (toast && event.relatedTarget instanceof Node && toast.contains(event.relatedTarget)) return
  hold(id, 'focus', false)
}
</script>

<template>
  <section
    class="a-toast-region"
    :class="{ 'a-toast-region--sheet-open': onlySheetsOpen }"
    :aria-label="label"
    data-test="toast-region"
  >
    <!-- Two live regions: errors interrupt, everything else waits its turn. -->
    <div role="status" aria-live="polite" class="a-toast-region__list">
      <TransitionGroup name="a-toast">
        <AToast
          v-for="toast in toasts.filter((t) => t.tone !== 'danger')"
          :key="toast.id"
          :message="toast.message"
          :tone="toast.tone"
          :action-label="toast.actionLabel"
          :dismiss-label="dismissLabel"
          @action="onAction(toast)"
          @dismiss="close(toast.id)"
          @pointerenter="onPointer(toast.id, $event, true)"
          @pointerleave="onPointer(toast.id, $event, false)"
          @focusin="hold(toast.id, 'focus', true)"
          @focusout="onFocusOut(toast.id, $event)"
        />
      </TransitionGroup>
    </div>
    <div role="alert" aria-live="assertive" class="a-toast-region__list">
      <TransitionGroup name="a-toast">
        <AToast
          v-for="toast in toasts.filter((t) => t.tone === 'danger')"
          :key="toast.id"
          :message="toast.message"
          :tone="toast.tone"
          :action-label="toast.actionLabel"
          :dismiss-label="dismissLabel"
          @action="onAction(toast)"
          @dismiss="close(toast.id)"
          @pointerenter="onPointer(toast.id, $event, true)"
          @pointerleave="onPointer(toast.id, $event, false)"
          @focusin="hold(toast.id, 'focus', true)"
          @focusout="onFocusOut(toast.id, $event)"
        />
      </TransitionGroup>
    </div>
  </section>
</template>

<style scoped>
.a-toast-region {
  position: fixed;
  right: var(--layout-gutter);
  bottom: var(--layout-gutter);
  z-index: var(--z-toast);
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  width: min(380px, calc(100vw - 2 * var(--layout-gutter)));
  pointer-events: none;
}

/*
 * Phones: toasts at the top, clear of bottom sheets and their confirm buttons. A side sheet alone
 * (the log) fills the screen with its close button top right, so then they go to the bottom.
 */
@media (max-width: 767px) {
  .a-toast-region {
    top: var(--layout-gutter);
    bottom: auto;
  }

  .a-toast-region--sheet-open {
    top: auto;
    bottom: var(--layout-gutter);
  }
}

/*
 * Wide pages: at the lower left, over the lots. On the right they lay over the next bid's buttons
 * (DT-09), and over a dialog's actions.
 */
@media (min-width: 900px) {
  .a-toast-region {
    right: auto;
    left: calc(var(--layout-left, var(--layout-gutter)) + var(--space-4));
  }
}

.a-toast-region__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.a-toast-region__list > * {
  pointer-events: auto;
}

.a-toast-enter-active,
.a-toast-leave-active {
  transition:
    opacity var(--duration-base) var(--ease-standard),
    transform var(--duration-base) var(--ease-standard);
}

.a-toast-enter-from,
.a-toast-leave-to {
  opacity: 0;
  transform: translateY(8px);
}
</style>
