<script setup lang="ts">
import { ref } from 'vue'
import type { IconName } from '../../icons/icons'
import { useField } from '../../composables/useField'
import AIcon from '../AIcon/AIcon.vue'
import type { ControlSize } from '../types'

defineOptions({ inheritAttrs: false })

const props = withDefaults(
  defineProps<{
    label: string
    /** Keep the label for screen readers only (e.g. a search box with an icon). */
    hideLabel?: boolean
    type?: 'text' | 'search' | 'email' | 'url' | 'password' | 'number' | 'tel' | 'date'
    placeholder?: string
    hint?: string
    /** Error message; also sets aria-invalid. */
    error?: string
    disabled?: boolean
    readonly?: boolean
    required?: boolean
    id?: string
    size?: ControlSize
    /** "search" is the pill-shaped search field from the board header. */
    variant?: 'default' | 'search'
    iconStart?: IconName
    /** Tabular figures for amounts. */
    numeric?: boolean
  }>(),
  {
    type: 'text',
    placeholder: undefined,
    hint: undefined,
    error: undefined,
    id: undefined,
    size: 'md',
    variant: 'default',
    iconStart: undefined,
  },
)

const model = defineModel<string | number>({ default: '' })
const { inputId, hintId, errorId, describedBy, invalid } = useField(props)
const inputEl = ref<HTMLInputElement>()

defineExpose({ focus: () => inputEl.value?.focus() })
</script>

<template>
  <div
    class="a-field"
    :class="[
      `a-field--${size}`,
      `a-input--${variant}`,
      { 'a-field--invalid': invalid, 'a-field--disabled': disabled },
    ]"
  >
    <label :for="inputId" class="a-field__label" :class="{ 'a-visually-hidden': hideLabel }">
      {{ label }}
    </label>
    <div class="a-field__control">
      <span v-if="iconStart || $slots['start']" class="a-field__adornment">
        <slot name="start"><AIcon v-if="iconStart" :name="iconStart" /></slot>
      </span>
      <input
        :id="inputId"
        ref="inputEl"
        v-model="model"
        v-bind="$attrs"
        class="a-field__native"
        :class="{ 'a-num': numeric }"
        :type="type"
        :placeholder="placeholder"
        :disabled="disabled"
        :readonly="readonly"
        :required="required"
        :aria-invalid="invalid ? 'true' : undefined"
        :aria-describedby="describedBy"
      />
      <span v-if="$slots['end']" class="a-field__adornment"><slot name="end" /></span>
    </div>
    <p v-if="error" :id="errorId" class="a-field__error">{{ error }}</p>
    <p v-if="hint" :id="hintId" class="a-field__hint">{{ hint }}</p>
  </div>
</template>

<style src="../field.css"></style>

<style scoped>
.a-input--search .a-field__control {
  border-color: transparent;
  padding: 0 var(--space-1-5) 0 var(--space-4);
}

.a-input--search .a-field__control:hover {
  border-color: var(--color-border-strong);
}

.a-input--search .a-field__native {
  text-overflow: ellipsis;
}

.a-input--search .a-field__native::-webkit-search-cancel-button {
  cursor: pointer;
}
</style>
