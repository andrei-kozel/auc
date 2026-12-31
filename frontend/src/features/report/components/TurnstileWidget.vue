<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, useTemplateRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABanner, AButton } from '@/shared/ui'
import { loadTurnstile, type TurnstileApi } from '../turnstile'

/**
 * The Turnstile check of the report and privacy forms. Emits the token when the check passes
 * and `undefined` when it expires or fails; `reset()` asks for a new token (after the server
 * refused one).
 */
const props = defineProps<{ siteKey: string }>()
const emit = defineEmits<{ token: [value: string | undefined] }>()
const { t, locale } = useI18n()

const container = useTemplateRef<HTMLDivElement>('container')
const failed = ref(false)
let api: TurnstileApi | undefined
let widgetId: string | undefined
let gone = false

async function start() {
  failed.value = false
  try {
    api = await loadTurnstile()
  } catch {
    failed.value = true
    return
  }
  if (gone || !container.value) return
  widgetId = api.render(container.value, {
    sitekey: props.siteKey,
    theme: 'auto',
    // Flexible follows the form but is never narrower than 300 px. A few pixels of that fit in
    // the form's padding (299 px at 360); a 320 px phone needs the compact box.
    size: container.value.clientWidth < 290 ? 'compact' : 'flexible',
    language: locale.value,
    callback: (token) => emit('token', token),
    'expired-callback': () => emit('token', undefined),
    'error-callback': () => emit('token', undefined),
  })
}

function reset() {
  emit('token', undefined)
  api?.reset(widgetId)
}

defineExpose({ reset })
onMounted(() => void start())
onBeforeUnmount(() => {
  gone = true
  if (widgetId !== undefined) api?.remove(widgetId)
})
</script>

<template>
  <div class="turnstile">
    <div ref="container" data-test="turnstile" />
    <ABanner v-if="failed" tone="danger" data-test="turnstile-failed">
      {{ t('report.check.loadFailed') }}
      <template #actions>
        <AButton variant="secondary" size="sm" @click="start">{{ t('common.retry') }}</AButton>
      </template>
    </ABanner>
  </div>
</template>

<style scoped>
.turnstile {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  /* Turnstile draws a 65 px tall box (the compact one, on the narrowest phones, is taller). */
  min-height: calc(var(--space-16) + var(--space-0-5));
}
</style>
