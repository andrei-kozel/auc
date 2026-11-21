<script setup lang="ts">
import { useId } from 'vue'
import { AButton } from '@/shared/ui'

/**
 * The big Spin button (design "3 · Wheel"). When spinning is not possible it stays focusable
 * (aria-disabled) and the reason is shown under it and tied to it with aria-describedby, so
 * keyboard and screen-reader users hear why. The `actions` slot offers a way out (pause the
 * timer, go to the queue).
 */
const props = defineProps<{
  label: string
  /** Why the wheel can't spin now; the button is soft-disabled while set. */
  reason?: string
  /** Warn but allow (not used for blocks). */
  note?: string
  busy?: boolean
}>()
const emit = defineEmits<{ spin: [] }>()

const reasonId = useId()

function onClick() {
  if (props.reason || props.busy) return
  emit('spin')
}
</script>

<template>
  <div class="spin">
    <AButton
      size="lg"
      icon-start="play"
      class="spin__button"
      :soft-disabled="!!reason"
      :loading="busy"
      :aria-describedby="reason || note ? reasonId : undefined"
      data-test="wheel-spin"
      @click="onClick"
    >
      {{ label }}
    </AButton>
    <div v-if="reason || note" :id="reasonId" class="spin__reason" data-test="wheel-spin-reason">
      <p>{{ reason || note }}</p>
      <div v-if="$slots.actions" class="spin__actions"><slot name="actions" /></div>
    </div>
  </div>
</template>

<style scoped>
.spin {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3);
  text-align: center;
}

.spin__button {
  min-width: 200px;
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-extrabold);
}

.spin__reason {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-2);
  max-width: 440px;
  padding: var(--space-2-5) var(--space-4);
  border-radius: var(--radius-banner);
  background: var(--color-warning-soft);
  color: var(--color-text);
  font-size: var(--font-size-md);
}

.spin__actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: var(--space-2);
}
</style>
