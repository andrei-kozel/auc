<script setup lang="ts">
import { ref, useId, watchEffect } from 'vue'

const props = withDefaults(
  defineProps<{
    /** Visible label; or use the default slot. */
    label?: string
    description?: string
    disabled?: boolean
    indeterminate?: boolean
    /** Filled, padded row as in the "My screen is hidden" confirmation. */
    card?: boolean
    id?: string
    name?: string
  }>(),
  { label: undefined, description: undefined, id: undefined, name: undefined },
)

const model = defineModel<boolean>({ default: false })
const generated = useId()
const inputId = props.id ?? `a-checkbox-${generated}`
const descId = `${inputId}-desc`
const inputEl = ref<HTMLInputElement>()

watchEffect(() => {
  if (inputEl.value) inputEl.value.indeterminate = props.indeterminate
})
</script>

<template>
  <label
    class="a-checkbox"
    :class="{ 'a-checkbox--card': card, 'a-checkbox--disabled': disabled }"
    :for="inputId"
  >
    <input
      :id="inputId"
      ref="inputEl"
      v-model="model"
      class="a-checkbox__input"
      type="checkbox"
      :name="name"
      :disabled="disabled"
      :aria-describedby="description ? descId : undefined"
    />
    <span class="a-checkbox__text">
      <span class="a-checkbox__label"
        ><slot>{{ label }}</slot></span
      >
      <span v-if="description" :id="descId" class="a-checkbox__description">{{ description }}</span>
    </span>
  </label>
</template>

<style scoped>
.a-checkbox {
  display: inline-flex;
  align-items: flex-start;
  gap: var(--space-2-5);
  font-size: var(--font-size-base);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
}

/* Touch screens: the row is a full-size target, the box and the first line in its middle. */
@media (pointer: coarse) {
  .a-checkbox {
    min-width: var(--touch-target-min);
    min-height: var(--touch-target-min);
    padding-block: calc((var(--touch-target-min) - 22px) / 2);
  }
}

.a-checkbox--card {
  display: flex;
  padding: var(--space-3) var(--space-3-5);
  border-radius: var(--radius-md);
  background: var(--color-surface-2);
}

.a-checkbox--disabled {
  color: var(--color-text-3);
  cursor: not-allowed;
}

/* Drawn here, not by the browser: Safari changes the shade of an accent-color. */
.a-checkbox__input {
  appearance: none;
  display: grid;
  place-content: center;
  flex: none;
  width: 20px;
  height: 20px;
  margin: 0;
  border: var(--border-width-strong) solid var(--color-border-strong);
  border-radius: var(--radius-xs);
  background: var(--color-surface-2);
  cursor: inherit;
  transition:
    background-color var(--duration-fast) var(--ease-standard),
    border-color var(--duration-fast) var(--ease-standard);
}

.a-checkbox__input:is(:checked, :indeterminate) {
  border-color: var(--color-accent);
  background: var(--color-accent);
}

.a-checkbox__input::before {
  width: 12px;
  height: 12px;
  background: var(--color-on-accent);
  clip-path: polygon(14% 48%, 0 62%, 38% 98%, 100% 24%, 86% 10%, 38% 70%);
  content: '';
  visibility: hidden;
}

.a-checkbox__input:is(:checked, :indeterminate)::before {
  visibility: visible;
}

.a-checkbox__input:indeterminate::before {
  clip-path: inset(5px 1px);
}

.a-checkbox__input:disabled {
  border-style: dashed;
  opacity: 0.6;
}

/* High-contrast modes replace our colours: the browser draws its own box there. */
@media (forced-colors: active) {
  .a-checkbox__input {
    appearance: auto;
  }

  .a-checkbox__input::before {
    content: none;
  }
}

.a-checkbox__text {
  display: flex;
  flex-direction: column;
  padding-top: 1px;
}

.a-checkbox__description {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-regular);
  color: var(--color-text-2);
}
</style>
