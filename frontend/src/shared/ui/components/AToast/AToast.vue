<script setup lang="ts">
import AIcon from '../AIcon/AIcon.vue'
import type { ToastTone } from './useToast'

withDefaults(
  defineProps<{
    message: string
    tone?: ToastTone
    actionLabel?: string
    /** Accessible name of the dismiss button; omit to hide it. */
    dismissLabel?: string
  }>(),
  { tone: 'neutral', actionLabel: undefined, dismissLabel: undefined },
)

const emit = defineEmits<{ action: []; dismiss: [] }>()
</script>

<template>
  <div class="a-toast" :class="`a-toast--${tone}`">
    <AIcon v-if="tone === 'danger'" name="alert-triangle" />
    <AIcon v-else-if="tone === 'success'" name="check" />
    <span class="a-toast__message">{{ message }}</span>
    <button v-if="actionLabel" type="button" class="a-toast__action" @click="emit('action')">
      {{ actionLabel }}
    </button>
    <button
      v-if="dismissLabel"
      type="button"
      class="a-toast__dismiss"
      :aria-label="dismissLabel"
      @click="emit('dismiss')"
    >
      <AIcon name="x" :size="14" />
    </button>
  </div>
</template>

<style scoped>
.a-toast {
  display: flex;
  align-items: center;
  gap: var(--space-2-5);
  width: 100%;
  min-height: var(--control-height-md);
  padding: var(--space-1-5) var(--space-1-5) var(--space-1-5) var(--space-3-5);
  border-radius: var(--radius-md);
  background: var(--color-inverse-bg);
  color: var(--color-inverse-fg);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  box-shadow: var(--shadow-2);
}

.a-toast--danger {
  background: var(--color-danger-soft);
  color: var(--color-danger);
}

.a-toast--success {
  background: var(--color-success-soft);
  color: var(--color-success);
}

.a-toast__message {
  flex: 1;
  padding: var(--space-1-5) 0;
}

.a-toast__action,
.a-toast__dismiss {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: var(--control-height-sm);
  padding: 0 var(--space-2-5);
  border: 0;
  border-radius: var(--radius-control);
  background: transparent;
  color: inherit;
  font-weight: var(--font-weight-semibold);
}

.a-toast__action {
  text-decoration: underline;
}

.a-toast__dismiss {
  width: var(--control-height-sm);
  padding: 0;
}

/* Touch screens: the action and Dismiss are full-size targets. */
@media (pointer: coarse) {
  .a-toast__action,
  .a-toast__dismiss {
    height: var(--touch-target-min);
  }

  .a-toast__dismiss {
    width: var(--touch-target-min);
  }
}

.a-toast__action:hover,
.a-toast__dismiss:hover {
  background: color-mix(in srgb, currentColor 14%, transparent);
}
</style>
