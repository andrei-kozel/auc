<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    value: number
    max?: number
    /** Accessible name, e.g. "Time left". */
    label: string
    /** Accessible value text, e.g. "64%" or "Step 1 of 2". */
    valueText?: string
    tone?: 'accent' | 'success' | 'warning' | 'danger'
    /** xs 4 px · sm 6 px */
    size?: 'xs' | 'sm'
    /** Split into equal segments (step indicator); value = completed segments. */
    segments?: number
  }>(),
  { max: 100, valueText: undefined, tone: 'accent', size: 'sm', segments: undefined },
)

const clamped = computed(() => Math.min(props.max, Math.max(0, props.value)))
const percent = computed(() => (props.max > 0 ? (clamped.value / props.max) * 100 : 0))
</script>

<template>
  <div
    class="a-progress"
    :class="[`a-progress--${tone}`, `a-progress--${size}`, { 'a-progress--segmented': segments }]"
    role="progressbar"
    :aria-label="label"
    :aria-valuemin="0"
    :aria-valuemax="segments ?? max"
    :aria-valuenow="clamped"
    :aria-valuetext="valueText"
  >
    <template v-if="segments">
      <span
        v-for="n in segments"
        :key="n"
        class="a-progress__segment"
        :class="{ 'a-progress__segment--done': n <= clamped }"
      />
    </template>
    <span v-else class="a-progress__bar" :style="{ transform: `translateX(${percent - 100}%)` }" />
  </div>
</template>

<style scoped>
.a-progress {
  --a-progress-fill: var(--color-accent);
  display: flex;
  gap: var(--space-1-5);
  width: 100%;
  height: 6px;
  overflow: hidden;
  border-radius: var(--radius-pill);
  background: var(--color-surface-3);
}

.a-progress--xs {
  height: 4px;
}

.a-progress--success {
  --a-progress-fill: var(--color-success);
}

.a-progress--warning {
  --a-progress-fill: var(--color-warning);
}

.a-progress--danger {
  --a-progress-fill: var(--color-danger);
}

.a-progress--segmented {
  background: transparent;
  overflow: visible;
}

/* Full width and moved to the left: moving is cheaper to animate than resizing. */
.a-progress__bar {
  width: 100%;
  height: 100%;
  border-radius: var(--radius-pill);
  background: var(--a-progress-fill);
  transition: transform var(--duration-slow) var(--ease-standard);
}

.a-progress__segment {
  flex: 1;
  height: 100%;
  border-radius: var(--radius-pill);
  background: var(--color-surface-3);
}

.a-progress__segment--done {
  background: var(--a-progress-fill);
}
</style>
