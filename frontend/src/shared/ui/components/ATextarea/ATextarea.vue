<script setup lang="ts">
import { computed } from 'vue'
import { useField } from '../../composables/useField'

defineOptions({ inheritAttrs: false })

const props = withDefaults(
  defineProps<{
    label: string
    hideLabel?: boolean
    placeholder?: string
    hint?: string
    error?: string
    disabled?: boolean
    readonly?: boolean
    required?: boolean
    id?: string
    rows?: number
    maxlength?: number
    /** Shows "used/max" under the field when maxlength is set. */
    showCount?: boolean
    resize?: 'none' | 'vertical'
  }>(),
  {
    placeholder: undefined,
    hint: undefined,
    error: undefined,
    id: undefined,
    rows: 3,
    maxlength: undefined,
    resize: 'vertical',
  },
)

const model = defineModel<string>({ default: '' })
const { inputId, hintId, errorId, describedBy, invalid } = useField(props)
const count = computed(() => `${model.value.length}/${props.maxlength}`)
</script>

<template>
  <div class="a-field" :class="{ 'a-field--invalid': invalid, 'a-field--disabled': disabled }">
    <label :for="inputId" class="a-field__label" :class="{ 'a-visually-hidden': hideLabel }">
      {{ label }}
    </label>
    <div class="a-field__control a-textarea__control">
      <textarea
        :id="inputId"
        v-model="model"
        v-bind="$attrs"
        class="a-field__native a-textarea__native"
        :style="{ resize }"
        :rows="rows"
        :maxlength="maxlength"
        :placeholder="placeholder"
        :disabled="disabled"
        :readonly="readonly"
        :required="required"
        :aria-invalid="invalid ? 'true' : undefined"
        :aria-describedby="describedBy"
      />
    </div>
    <div v-if="error || hint || (showCount && maxlength)" class="a-textarea__meta">
      <div>
        <p v-if="error" :id="errorId" class="a-field__error">{{ error }}</p>
        <p v-if="hint" :id="hintId" class="a-field__hint">{{ hint }}</p>
      </div>
      <span v-if="showCount && maxlength" class="a-field__hint a-num">{{ count }}</span>
    </div>
  </div>
</template>

<style src="../field.css"></style>

<style scoped>
.a-textarea__control {
  padding: var(--space-3);
  align-items: stretch;
}

.a-textarea__native {
  line-height: var(--line-height-body);
}

.a-textarea__meta {
  display: flex;
  justify-content: space-between;
  gap: var(--space-2);
}
</style>
