<script setup lang="ts">
import { AButton } from '@/shared/ui'

/**
 * The Spin button in the wheel page's toolbar (design "3 · Wheel"). When spinning is not
 * possible it stays focusable (aria-disabled) and points at the page's reason with
 * aria-describedby, so keyboard and screen-reader users hear why.
 */
const props = defineProps<{
  label: string
  /** Spinning is not possible now; the reason is the element `describedby` names. */
  blocked?: boolean
  describedby?: string
  busy?: boolean
}>()
const emit = defineEmits<{ spin: [] }>()

function onClick() {
  if (props.blocked || props.busy) return
  emit('spin')
}
</script>

<template>
  <AButton
    icon-start="play"
    class="spin-button"
    :soft-disabled="blocked"
    :loading="busy"
    :aria-describedby="describedby"
    data-test="wheel-spin"
    @click="onClick"
  >
    {{ label }}
  </AButton>
</template>

<style scoped>
.spin-button {
  min-width: 120px;
  height: 48px;
  padding-inline: var(--space-6);
  font-family: var(--font-display);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-extrabold);
}
</style>
