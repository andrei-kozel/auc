<script setup lang="ts" generic="T extends string">
import { nextTick, ref } from 'vue'
import type { IconName } from '../../icons/icons'
import AIcon from '../AIcon/AIcon.vue'

export interface SegmentedOption<V> {
  value: V
  label: string
  icon?: IconName
  disabled?: boolean
}

const props = withDefaults(
  defineProps<{
    options: SegmentedOption<T>[]
    /** Accessible name of the group. */
    label: string
    size?: 'sm' | 'md'
    /** Stretch segments to fill the width. */
    block?: boolean
    /**
     * For long names: below this width of the control (px) every segment is a row of its own,
     * instead of two in the first row and one under them.
     */
    stack?: number
  }>(),
  { size: 'md', stack: undefined },
)

const model = defineModel<T>({ required: true })
const buttons = ref<HTMLButtonElement[]>([])

function enabledIndexes() {
  return props.options.flatMap((o, i) => (o.disabled ? [] : [i]))
}

async function move(from: number, delta: number) {
  const enabled = enabledIndexes()
  if (!enabled.length) return
  const pos = enabled.indexOf(from)
  const next = enabled[(pos + delta + enabled.length) % enabled.length]
  if (next === undefined) return
  const option = props.options[next]
  if (!option) return
  model.value = option.value
  await nextTick()
  buttons.value[next]?.focus()
}

function onKeydown(event: KeyboardEvent, index: number) {
  if (event.key === 'ArrowRight' || event.key === 'ArrowDown') {
    event.preventDefault()
    void move(index, 1)
  } else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') {
    event.preventDefault()
    void move(index, -1)
  }
}

function isTabStop(option: SegmentedOption<T>, index: number) {
  if (props.options.some((o) => o.value === model.value)) return option.value === model.value
  return index === enabledIndexes()[0]
}
</script>

<template>
  <div
    class="a-segmented"
    :class="[`a-segmented--${size}`, { 'a-segmented--block': block, 'a-segmented--stack': stack }]"
    :style="stack ? { '--a-segmented-line': `${stack}px` } : undefined"
    role="radiogroup"
    :aria-label="label"
  >
    <button
      v-for="(option, index) in options"
      :key="option.value"
      ref="buttons"
      type="button"
      role="radio"
      class="a-segmented__item"
      :aria-checked="option.value === model"
      :tabindex="isTabStop(option, index) ? 0 : -1"
      :disabled="option.disabled"
      @click="model = option.value"
      @keydown="onKeydown($event, index)"
    >
      <AIcon v-if="option.icon" :name="option.icon" />
      {{ option.label }}
    </button>
  </div>
</template>

<style scoped>
/* Names that do not fit side by side go to the next line instead of leaving the control. */
.a-segmented {
  display: inline-flex;
  flex-wrap: wrap;
  max-width: 100%;
  gap: var(--space-1);
  padding: var(--space-1);
  border-radius: var(--radius-md);
  background: var(--color-surface-2);
}

.a-segmented--block {
  display: flex;
}

.a-segmented__item {
  display: inline-flex;
  /* When a layout stretches the control (a settings column), the segments start equal and share the width
     so no empty band is left on the right and every label stays centred in its segment. */
  flex: 1 1 0;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  white-space: nowrap;
  height: var(--control-height-md);
  padding: 0 var(--space-4);
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  transition:
    background-color var(--duration-fast) var(--ease-standard),
    color var(--duration-fast) var(--ease-standard);
}

.a-segmented--sm .a-segmented__item {
  height: 36px;
}

.a-segmented--stack {
  display: flex;
}

/* Nothing (the segments share one line) or far more than there is (each fills a line). */
.a-segmented--stack .a-segmented__item {
  flex-basis: calc((var(--a-segmented-line) - 100%) * 999);
}

/* Touch screens: every segment is a full-size target, the short "%" included. Each starts at the
   width of its text, so that the minimum counts when the control works out its own width. */
@media (pointer: coarse) {
  .a-segmented__item,
  .a-segmented--sm .a-segmented__item {
    min-width: var(--touch-target-min);
    height: var(--touch-target-min);
  }

  .a-segmented:not(.a-segmented--stack) .a-segmented__item {
    flex-basis: auto;
  }
}

.a-segmented__item:hover:not(:disabled, [aria-checked='true']) {
  color: var(--color-text);
}

.a-segmented__item[aria-checked='true'] {
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
  color: var(--color-text);
  font-weight: var(--font-weight-medium);
}

.a-segmented__item:disabled {
  color: var(--color-text-3);
}
</style>
