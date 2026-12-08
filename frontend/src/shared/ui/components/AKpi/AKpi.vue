<script setup lang="ts">
import type { Tone } from '../types'

withDefaults(
  defineProps<{
    label: string
    value: string
    /** e.g. "+8 this month" */
    delta?: string
    deltaTone?: Extract<Tone, 'success' | 'danger' | 'neutral'>
    /** Accent-filled tile for the headline number. */
    accent?: boolean
  }>(),
  { delta: undefined, deltaTone: 'success' },
)
</script>

<template>
  <div class="a-kpi" :class="{ 'a-kpi--accent': accent }">
    <p class="a-kpi__label">{{ label }}</p>
    <p class="a-kpi__value a-num">{{ value }}</p>
    <p v-if="delta" class="a-kpi__delta" :class="`a-kpi__delta--${deltaTone}`">{{ delta }}</p>
  </div>
</template>

<style scoped>
.a-kpi {
  display: flex;
  flex-direction: column;
  min-width: 0;
  padding: var(--space-3-5);
  border-radius: var(--radius-banner);
  background: var(--color-surface-2);
}

.a-kpi__label {
  font-size: var(--font-size-sm);
  color: var(--color-text-2);
}

.a-kpi__value {
  font-family: var(--font-display);
  font-size: var(--font-size-5xl);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-heading);
}

.a-kpi__delta {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.a-kpi__delta--success {
  color: var(--color-success);
}

.a-kpi__delta--danger {
  color: var(--color-danger);
}

.a-kpi__delta--neutral {
  color: var(--color-text-2);
}

.a-kpi--accent {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.a-kpi--accent .a-kpi__label {
  color: inherit;
  opacity: 0.85;
}

.a-kpi--accent .a-kpi__delta {
  color: inherit;
}
</style>
