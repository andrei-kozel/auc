<script setup lang="ts">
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
  dismiss(toast.id)
}
</script>

<template>
  <section class="a-toast-region" :aria-label="label">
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
          @dismiss="dismiss(toast.id)"
          @mouseenter="pause(toast.id)"
          @mouseleave="resume(toast.id)"
          @focusin="pause(toast.id)"
          @focusout="resume(toast.id)"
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
          @dismiss="dismiss(toast.id)"
          @mouseenter="pause(toast.id)"
          @mouseleave="resume(toast.id)"
          @focusin="pause(toast.id)"
          @focusout="resume(toast.id)"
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
