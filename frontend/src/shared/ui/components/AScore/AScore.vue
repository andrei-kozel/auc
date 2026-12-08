<script setup lang="ts">
import { computed } from 'vue'
import AIcon from '../AIcon/AIcon.vue'
import { bandTone, defaultThresholds, scoreBand, type ScoreThresholds } from './score'

const props = withDefaults(
  defineProps<{
    score: number
    max?: number
    thresholds?: ScoreThresholds
    /** sm: pill for bid cards · md: pill with band text · lg: large number for the review queue */
    size?: 'sm' | 'md' | 'lg'
    /** Accessible text, e.g. "AI score 9 of 10, auto-add". Defaults to the visible text. */
    label?: string
  }>(),
  { max: 10, thresholds: () => defaultThresholds, size: 'md', label: undefined },
)

const band = computed(() => scoreBand(props.score, props.thresholds))
const tone = computed(() => bandTone[band.value])
</script>

<template>
  <span
    class="a-score a-num"
    :class="[`a-score--${size}`, `a-score--${tone}`]"
    :data-band="band"
    :role="label ? 'img' : undefined"
    :aria-label="label"
  >
    <AIcon v-if="size !== 'lg'" name="sparkle" :size="12" />
    <span class="a-score__value"
      >{{ score }}<span class="a-score__max">/{{ max }}</span></span
    >
    <span v-if="$slots['default']" class="a-score__text"><slot /></span>
  </span>
</template>

<style scoped>
.a-score {
  --a-score-fg: var(--color-success);
  --a-score-bg: var(--color-success-soft);
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  flex: none;
  height: var(--control-height-xs);
  padding: 0 9px;
  border-radius: var(--radius-pill);
  background: var(--a-score-bg);
  color: var(--a-score-fg);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  line-height: 1;
  white-space: nowrap;
}

.a-score--warning {
  --a-score-fg: var(--color-warning);
  --a-score-bg: var(--color-warning-soft);
}

.a-score--danger {
  --a-score-fg: var(--color-danger);
  --a-score-bg: var(--color-danger-soft);
}

.a-score--sm {
  height: 22px;
  padding: 0 var(--space-2);
  font-size: var(--font-size-xs);
}

.a-score--lg {
  height: auto;
  padding: 0;
  gap: var(--space-2-5);
  background: transparent;
}

.a-score--lg .a-score__value {
  font-family: var(--font-display);
  font-size: var(--font-size-7xl);
}

.a-score--lg .a-score__max {
  font-size: var(--font-size-lg);
  color: var(--color-text-2);
}

.a-score--lg .a-score__text {
  display: inline-flex;
  align-items: center;
  height: var(--control-height-xs);
  padding: 0 9px;
  border-radius: var(--radius-pill);
  background: var(--a-score-bg);
  font-size: var(--font-size-sm);
}
</style>
