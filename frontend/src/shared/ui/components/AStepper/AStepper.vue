<script setup lang="ts">
import { computed, useId } from 'vue'
import AIcon from '../AIcon/AIcon.vue'

const props = withDefaults(
  defineProps<{
    label: string
    /** Accessible names for the − and + buttons (i18n). */
    decreaseLabel: string
    increaseLabel: string
    min?: number
    max?: number
    step?: number
    /** Formats the visible value and aria-valuetext, e.g. v => `${v} pts`. */
    format?: (value: number) => string
    disabled?: boolean
  }>(),
  { min: Number.NEGATIVE_INFINITY, max: Number.POSITIVE_INFINITY, step: 1, format: undefined },
)

const model = defineModel<number>({ default: 0 })
const labelId = `a-stepper-${useId()}`
const text = computed(() => (props.format ? props.format(model.value) : String(model.value)))

function clamp(value: number) {
  return Math.min(props.max, Math.max(props.min, value))
}

function set(value: number) {
  if (!props.disabled) model.value = clamp(value)
}

function onKeydown(event: KeyboardEvent) {
  const actions: Record<string, () => void> = {
    ArrowUp: () => set(model.value + props.step),
    ArrowRight: () => set(model.value + props.step),
    ArrowDown: () => set(model.value - props.step),
    ArrowLeft: () => set(model.value - props.step),
    PageUp: () => set(model.value + props.step * 10),
    PageDown: () => set(model.value - props.step * 10),
    Home: () => Number.isFinite(props.min) && set(props.min),
    End: () => Number.isFinite(props.max) && set(props.max),
  }
  const action = actions[event.key]
  if (action) {
    event.preventDefault()
    action()
  }
}
</script>

<template>
  <div class="a-stepper" :class="{ 'a-stepper--disabled': disabled }">
    <span :id="labelId" class="a-stepper__label">{{ label }}</span>
    <div class="a-stepper__control">
      <button
        type="button"
        class="a-stepper__button"
        :aria-label="decreaseLabel"
        :disabled="disabled || model <= min"
        tabindex="-1"
        @click="set(model - step)"
      >
        <AIcon name="minus" />
      </button>
      <span
        class="a-stepper__value a-num"
        role="spinbutton"
        :tabindex="disabled ? -1 : 0"
        :aria-labelledby="labelId"
        :aria-valuenow="model"
        :aria-valuemin="Number.isFinite(min) ? min : undefined"
        :aria-valuemax="Number.isFinite(max) ? max : undefined"
        :aria-valuetext="format ? text : undefined"
        :aria-disabled="disabled ? 'true' : undefined"
        @keydown="onKeydown"
        >{{ text }}</span
      >
      <button
        type="button"
        class="a-stepper__button"
        :aria-label="increaseLabel"
        :disabled="disabled || model >= max"
        tabindex="-1"
        @click="set(model + step)"
      >
        <AIcon name="plus" />
      </button>
    </div>
  </div>
</template>

<style scoped>
.a-stepper {
  display: flex;
  flex-direction: column;
  gap: var(--space-1-5);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
}

.a-stepper__control {
  display: flex;
  align-items: center;
  height: var(--control-height-md);
  border: var(--border-width) solid var(--color-border-strong);
  border-radius: var(--radius-control);
  background: var(--color-surface-2);
}

.a-stepper__button {
  display: flex;
  align-items: center;
  justify-content: center;
  width: var(--space-10);
  height: 100%;
  padding: 0;
  border: 0;
  border-radius: var(--radius-control);
  background: transparent;
}

/* Touch screens: the buttons are full-size targets inside the border. */
@media (pointer: coarse) {
  .a-stepper__control {
    height: calc(var(--touch-target-min) + 2 * var(--border-width));
  }

  .a-stepper__button {
    width: var(--touch-target-min);
  }
}

.a-stepper__button:hover:not(:disabled) {
  background: var(--color-surface-3);
}

.a-stepper__button:disabled {
  color: var(--color-text-3);
}

.a-stepper__value {
  flex: 1;
  text-align: center;
  font-size: var(--font-size-base);
  font-weight: var(--font-weight-medium);
  border-radius: var(--radius-xs);
}

.a-stepper--disabled {
  color: var(--color-text-3);
}

.a-stepper--disabled .a-stepper__control {
  border-style: dashed;
}
</style>
