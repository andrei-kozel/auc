<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AInput, AModal } from '@/shared/ui'

/**
 * One field and a submit button in a dialog, a bottom sheet on a phone (M4-08): new lot from a
 * bid, rename, add points. The field sits at the top of the sheet, so it stays above the
 * on-screen keyboard. `submit` gets the trimmed text; the caller validates (`error`), sends and
 * closes the sheet itself.
 */
const props = withDefaults(
  defineProps<{
    title: string
    label: string
    submitLabel: string
    /** The field's text when the sheet opens. */
    initial?: string
    /** Digits keyboard and tabular numbers. */
    numeric?: boolean
    maxlength?: number
    /** Shown under the field after a submit. */
    error?: string
    hint?: string
    busy?: boolean
  }>(),
  {
    initial: '',
    numeric: false,
    maxlength: undefined,
    error: undefined,
    hint: undefined,
    busy: false,
  },
)
const emit = defineEmits<{ submit: [value: string] }>()
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
const value = ref('')
const tried = ref(false)
const field = ref<InstanceType<typeof AInput>>()

// Immediate: a card mounts its sheet when it is first asked for, already open.
watch(
  open,
  async (isOpen) => {
    if (!isOpen) return
    value.value = props.initial
    tried.value = false
    await nextTick()
    field.value?.focus()
  },
  { immediate: true },
)

function submit() {
  tried.value = true
  const text = value.value.trim()
  if (!text || props.busy) return
  emit('submit', text)
}
</script>

<template>
  <AModal v-model:open="open" :title="title" :close-label="t('tableTools.close')" size="sm">
    <form class="prompt" data-test="prompt-sheet" @submit.prevent="submit">
      <AInput
        ref="field"
        v-model="value"
        :label="label"
        :numeric="numeric"
        :inputmode="numeric ? 'numeric' : undefined"
        :maxlength="maxlength"
        :error="tried ? error : undefined"
        :hint="hint"
        enterkeyhint="done"
        data-test="prompt-input"
      />
      <AButton
        type="submit"
        block
        :loading="busy"
        :disabled="!value.trim()"
        data-test="prompt-submit"
      >
        {{ submitLabel }}
      </AButton>
    </form>
  </AModal>
</template>

<style scoped>
.prompt {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
</style>
