<script setup lang="ts">
import { ref, useId } from 'vue'
import AButton from '../AButton/AButton.vue'

/**
 * A file field that looks like the rest and speaks the app's language: the browser's own one says
 * "Choose File" in the browser's. Extra attributes (`accept`, `data-test`) go to the input.
 */
defineOptions({ inheritAttrs: false })
defineProps<{
  label: string
  /** The button, e.g. "Choose a file". */
  button: string
  /** The chosen file's name, next to the button. */
  fileName?: string
  disabled?: boolean
}>()
const emit = defineEmits<{ change: [event: Event] }>()

const input = ref<HTMLInputElement>()
const labelId = `a-file-picker-${useId()}`
</script>

<template>
  <div class="a-file-picker" role="group" :aria-labelledby="labelId">
    <span :id="labelId" class="a-file-picker__label">{{ label }}</span>
    <div class="a-file-picker__row">
      <AButton
        variant="secondary"
        size="sm"
        class="a-file-picker__button"
        :disabled="disabled"
        :aria-describedby="labelId"
        @click="input?.click()"
      >
        {{ button }}
      </AButton>
      <!-- The button stands for it: out of the tab order and unseen by screen readers. -->
      <input
        v-bind="$attrs"
        ref="input"
        type="file"
        class="a-visually-hidden"
        tabindex="-1"
        aria-hidden="true"
        :disabled="disabled"
        @change="emit('change', $event)"
      />
      <span v-if="fileName" class="a-file-picker__name" role="status" :title="fileName">{{
        fileName
      }}</span>
    </div>
  </div>
</template>

<style scoped>
.a-file-picker {
  display: flex;
  flex-direction: column;
  gap: var(--space-1-5);
}

.a-file-picker__label {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
}

.a-file-picker__row {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.a-file-picker__button {
  flex: none;
}

.a-file-picker__name {
  min-width: 0;
  overflow: hidden;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
  white-space: nowrap;
  text-overflow: ellipsis;
}
</style>
