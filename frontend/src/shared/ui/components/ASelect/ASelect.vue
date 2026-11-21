<script setup lang="ts" generic="T extends string | number">
import { useField } from '../../composables/useField'
import AIcon from '../AIcon/AIcon.vue'
import type { ControlSize } from '../types'

export interface SelectOption<V> {
  value: V
  label: string
  disabled?: boolean
}

defineOptions({ inheritAttrs: false })

const props = withDefaults(
  defineProps<{
    label: string
    options: SelectOption<T>[]
    hideLabel?: boolean
    /** Shown as a disabled first option when nothing is selected. */
    placeholder?: string
    hint?: string
    error?: string
    disabled?: boolean
    required?: boolean
    id?: string
    size?: ControlSize
  }>(),
  {
    placeholder: undefined,
    hint: undefined,
    error: undefined,
    id: undefined,
    size: 'md',
  },
)

const model = defineModel<T | undefined>()
const { inputId, hintId, errorId, describedBy, invalid } = useField(props)
</script>

<template>
  <div
    class="a-field"
    :class="[`a-field--${size}`, { 'a-field--invalid': invalid, 'a-field--disabled': disabled }]"
  >
    <label :for="inputId" class="a-field__label" :class="{ 'a-visually-hidden': hideLabel }">
      {{ label }}
    </label>
    <div class="a-field__control a-select__control">
      <select
        :id="inputId"
        v-model="model"
        v-bind="$attrs"
        class="a-field__native a-select__native"
        :disabled="disabled"
        :required="required"
        :aria-invalid="invalid ? 'true' : undefined"
        :aria-describedby="describedBy"
      >
        <option v-if="placeholder" :value="undefined" disabled>{{ placeholder }}</option>
        <option
          v-for="option in options"
          :key="option.value"
          :value="option.value"
          :disabled="option.disabled"
        >
          {{ option.label }}
        </option>
      </select>
      <AIcon class="a-select__chevron" name="chevron-down" />
    </div>
    <p v-if="error" :id="errorId" class="a-field__error">{{ error }}</p>
    <p v-if="hint" :id="hintId" class="a-field__hint">{{ hint }}</p>
  </div>
</template>

<style src="../field.css"></style>

<style scoped>
.a-select__control {
  position: relative;
  padding: 0;
}

.a-select__native {
  appearance: none;
  padding: 0 calc(var(--space-3) + var(--icon-size-md) + var(--space-2)) 0 var(--space-3);
  cursor: pointer;
}

.a-select__native option {
  background: var(--color-surface);
  color: var(--color-text);
}

.a-select__chevron {
  position: absolute;
  right: var(--space-3);
  pointer-events: none;
  color: var(--color-text-2);
}
</style>
