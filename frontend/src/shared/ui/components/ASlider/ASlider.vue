<script setup lang="ts">
import { computed, useId } from 'vue'

const props = withDefaults(
  defineProps<{
    label: string
    min?: number
    max?: number
    step?: number
    disabled?: boolean
    /** Formats the visible value and aria-valuetext, e.g. v => `${v} / 10`. */
    format?: (value: number) => string
    hideValue?: boolean
    id?: string
  }>(),
  { min: 0, max: 100, step: 1, format: undefined, id: undefined },
)

const model = defineModel<number>({ default: 0 })
const generated = useId()
const inputId = props.id ?? `a-slider-${generated}`

const text = computed(() => (props.format ? props.format(model.value) : String(model.value)))
const fill = computed(() => {
  const span = props.max - props.min
  return span > 0 ? ((model.value - props.min) / span) * 100 : 0
})

function onInput(event: Event) {
  model.value = Number((event.target as HTMLInputElement).value)
}
</script>

<template>
  <div class="a-slider" :class="{ 'a-slider--disabled': disabled }">
    <div class="a-slider__head">
      <label :for="inputId">{{ label }}</label>
      <span v-if="!hideValue" class="a-num" aria-hidden="true">{{ text }}</span>
    </div>
    <input
      :id="inputId"
      class="a-slider__input"
      type="range"
      :min="min"
      :max="max"
      :step="step"
      :value="model"
      :disabled="disabled"
      :aria-valuetext="format ? text : undefined"
      :style="{ '--a-slider-fill': `${fill}%` }"
      @input="onInput"
    />
  </div>
</template>

<style scoped>
.a-slider {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.a-slider__head {
  display: flex;
  justify-content: space-between;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
}

.a-slider--disabled {
  color: var(--color-text-3);
}

.a-slider__input {
  --a-slider-track: 6px;
  --a-slider-thumb: 20px;
  appearance: none;
  width: 100%;
  height: var(--a-slider-thumb);
  margin: 0;
  background: transparent;
  cursor: pointer;
}

.a-slider__input:disabled {
  cursor: not-allowed;
}

.a-slider__input::-webkit-slider-runnable-track {
  height: var(--a-slider-track);
  border-radius: var(--radius-pill);
  background: linear-gradient(
    to right,
    var(--color-accent) var(--a-slider-fill),
    var(--color-surface-3) var(--a-slider-fill)
  );
}

.a-slider__input::-moz-range-track {
  height: var(--a-slider-track);
  border-radius: var(--radius-pill);
  background: var(--color-surface-3);
}

.a-slider__input::-moz-range-progress {
  height: var(--a-slider-track);
  border-radius: var(--radius-pill);
  background: var(--color-accent);
}

.a-slider__input::-webkit-slider-thumb {
  appearance: none;
  width: var(--a-slider-thumb);
  height: var(--a-slider-thumb);
  margin-top: calc((var(--a-slider-track) - var(--a-slider-thumb)) / 2);
  border: 3px solid var(--color-accent);
  border-radius: var(--radius-pill);
  background: var(--color-surface);
}

.a-slider__input::-moz-range-thumb {
  box-sizing: border-box;
  width: var(--a-slider-thumb);
  height: var(--a-slider-thumb);
  border: 3px solid var(--color-accent);
  border-radius: var(--radius-pill);
  background: var(--color-surface);
}

.a-slider__input:disabled::-webkit-slider-runnable-track {
  background: linear-gradient(
    to right,
    var(--color-text-3) var(--a-slider-fill),
    var(--color-surface-3) var(--a-slider-fill)
  );
}

.a-slider__input:disabled::-moz-range-progress {
  background: var(--color-text-3);
}

.a-slider__input:disabled::-webkit-slider-thumb {
  border-color: var(--color-text-3);
}

.a-slider__input:disabled::-moz-range-thumb {
  border-color: var(--color-text-3);
}
</style>
