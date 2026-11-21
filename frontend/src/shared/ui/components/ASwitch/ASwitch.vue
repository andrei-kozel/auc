<script setup lang="ts">
import { useId } from 'vue'

const props = withDefaults(
  defineProps<{
    /** Visible label; or use the default slot. */
    label?: string
    description?: string
    disabled?: boolean
    id?: string
  }>(),
  { label: undefined, description: undefined, id: undefined },
)

const model = defineModel<boolean>({ default: false })
const generated = useId()
const switchId = props.id ?? `a-switch-${generated}`
const labelId = `${switchId}-label`
const descId = `${switchId}-desc`

function toggle() {
  if (!props.disabled) model.value = !model.value
}
</script>

<template>
  <div class="a-switch" :class="{ 'a-switch--disabled': disabled }">
    <span class="a-switch__text">
      <span :id="labelId" class="a-switch__label" @click="toggle"
        ><slot>{{ label }}</slot></span
      >
      <span v-if="description" :id="descId" class="a-switch__description">{{ description }}</span>
    </span>
    <button
      :id="switchId"
      type="button"
      role="switch"
      class="a-switch__track"
      :aria-checked="model"
      :aria-labelledby="labelId"
      :aria-describedby="description ? descId : undefined"
      :disabled="disabled"
      @click="toggle"
    >
      <span class="a-switch__thumb" />
    </button>
  </div>
</template>

<style scoped>
.a-switch {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  font-weight: var(--font-weight-semibold);
}

.a-switch__text {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.a-switch__label {
  cursor: pointer;
}

.a-switch__description {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-regular);
  color: var(--color-text-2);
}

.a-switch__track {
  position: relative;
  flex: none;
  width: 48px;
  height: 28px;
  padding: 0;
  border: var(--border-width) solid var(--color-border-strong);
  border-radius: var(--radius-pill);
  background: var(--color-surface-3);
  transition:
    background-color var(--duration-base) var(--ease-standard),
    border-color var(--duration-base) var(--ease-standard);
}

.a-switch__thumb {
  position: absolute;
  top: 3px;
  left: 3px;
  width: 20px;
  height: 20px;
  border-radius: var(--radius-pill);
  background: var(--color-text-2);
  transition:
    transform var(--duration-base) var(--ease-standard),
    background-color var(--duration-base) var(--ease-standard);
}

.a-switch__track[aria-checked='true'] {
  border-color: var(--color-accent);
  background: var(--color-accent);
}

.a-switch__track[aria-checked='true'] .a-switch__thumb {
  transform: translateX(20px);
  background: var(--color-on-accent);
}

.a-switch--disabled {
  color: var(--color-text-3);
}

.a-switch--disabled .a-switch__label {
  cursor: not-allowed;
}

.a-switch__track:disabled {
  border-style: dashed;
  opacity: 0.6;
}
</style>
