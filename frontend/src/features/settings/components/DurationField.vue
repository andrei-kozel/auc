<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AInput, formatDuration } from '@/shared/ui'
import { parseDuration } from '@/shared/lib/amount'

/** A duration typed as m:ss or h:mm:ss, bound to milliseconds. Emits `valid` with its state. */
const props = defineProps<{
  label: string
  hint?: string
  minMs: number
  maxMs: number
  disabled?: boolean
  hideLabel?: boolean
  /**
   * Changes when the parent replaces the value wholesale (discard, use the other tab's settings):
   * the field then shows the model again, even if it held text that could not be parsed.
   */
  resetKey?: number
}>()
const model = defineModel<number>({ required: true })
const emit = defineEmits<{ valid: [ok: boolean] }>()

const { t } = useI18n()
const text = ref(formatDuration(model.value / 1000))

function showModel() {
  text.value = formatDuration(model.value / 1000)
}

watch(model, (ms) => {
  if (parseDuration(text.value) !== ms) showModel()
})
watch(() => props.resetKey, showModel)

const parsed = computed(() => {
  const value = text.value.trim()
  // Zero written as 0, 0:00 or 0:00:00 (at most hours, minutes and seconds).
  if (/^0+(:0+){0,2}$/.test(value)) return 0
  return parseDuration(value)
})

const error = computed(() => {
  if (parsed.value === undefined) return t('settings.durationInvalid')
  if (parsed.value < props.minMs || parsed.value > props.maxMs)
    return t('settings.durationRange', {
      min: formatDuration(props.minMs / 1000),
      max: formatDuration(props.maxMs / 1000),
    })
  return undefined
})

// A switched-off field cannot be fixed by the user, so it must not keep blocking Save.
watch(
  () => props.disabled,
  (off) => {
    if (off && error.value) showModel()
  },
)

watch(
  [parsed, error],
  ([value, message]) => {
    emit('valid', !message)
    if (!message && value !== undefined && value !== model.value) model.value = value
  },
  { immediate: true },
)
</script>

<template>
  <AInput
    v-model="text"
    :label="label"
    :hide-label="hideLabel"
    :hint="hint"
    :error="error"
    :disabled="disabled"
    numeric
    inputmode="numeric"
    size="sm"
  />
</template>
