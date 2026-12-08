<script setup lang="ts">
import { computed } from 'vue'
import { formatDuration } from './formatDuration'

const props = withDefaults(
  defineProps<{
    /** Remaining (or elapsed) time in seconds. */
    seconds: number
    /** lg 92 px (board) · md 44 px (moderator, mobile) · sm 30 px (lists) */
    size?: 'sm' | 'md' | 'lg'
    /** Last-seconds emphasis. */
    urgent?: boolean
    /** Dimmed while paused. */
    paused?: boolean
    /** Renders a button that emits "edit" (click on digits to type a time). */
    editable?: boolean
    /** Accessible name, e.g. "Time left 12 minutes 47 seconds. Click to type a time". */
    label?: string
  }>(),
  { size: 'lg', label: undefined },
)

const emit = defineEmits<{ edit: [] }>()
const text = computed(() => formatDuration(props.seconds))
</script>

<template>
  <component
    :is="editable ? 'button' : 'span'"
    :type="editable ? 'button' : undefined"
    class="a-timer a-num"
    :class="[`a-timer--${size}`, { 'a-timer--urgent': urgent, 'a-timer--paused': paused }]"
    :aria-label="label"
    :role="!editable && label ? 'timer' : undefined"
    @click="editable && emit('edit')"
  >
    <time :datetime="`PT${Math.max(0, Math.floor(seconds))}S`">{{ text }}</time>
  </component>
</template>

<style scoped>
.a-timer {
  display: inline-block;
  padding: 0;
  border: 0;
  border-radius: var(--radius-control);
  background: transparent;
  color: var(--color-text);
  font-family: var(--font-display);
  font-size: var(--text-timer-size);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-none);
  letter-spacing: var(--letter-spacing-timer);
  text-align: center;
  transition: color var(--duration-base) var(--ease-standard);
}

button.a-timer {
  cursor: text;
}

.a-timer--md {
  font-size: var(--font-size-9xl);
}

.a-timer--sm {
  font-size: var(--font-size-7xl);
  letter-spacing: var(--letter-spacing-display);
}

.a-timer--paused {
  color: var(--color-text-2);
}

.a-timer--urgent {
  color: var(--color-danger);
}
</style>
