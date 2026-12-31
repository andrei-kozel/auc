<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABanner, AButton } from '@/shared/ui'
import type { RedemptionActionResult } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { commandErrorMessage } from '@/features/auction/commandErrors'
import { actionErrorText, skippedSummary } from '../wording'

/** What an Accept or Refund did, with the skipped rows explained. */
const props = defineProps<{
  result: RedemptionActionResult
  /** The request error that stopped a bulk action after some chunks went through (M23). */
  failure: unknown
}>()
const emit = defineEmits<{ close: [] }>()

const { t } = useI18n()
const fmt = useFormat()

const tone = computed(() => {
  if (props.result.error || props.failure !== null) return 'danger'
  return props.result.skipped.length ? 'warning' : 'success'
})

const lines = computed(() => {
  const skipped = skippedSummary(props.result.skipped, t, fmt.num)
  if (props.failure !== null)
    skipped.push(
      t('redemptions.failedBecause', {
        reason: commandErrorMessage(props.failure, t, undefined, fmt.num),
      }),
    )
  else if (props.result.error)
    skipped.push(t('redemptions.failedBecause', { reason: actionErrorText(props.result.error, t) }))
  return skipped
})

const root = ref<HTMLElement>()
defineExpose({ focus: () => root.value?.focus() })
</script>

<template>
  <div ref="root" class="result" tabindex="-1">
    <ABanner :tone="tone" compact data-test="redemptions-result">
      <span class="a-num">{{
        t('redemptions.result', {
          accepted: fmt.num(result.accepted),
          refunded: fmt.num(result.refunded),
        })
      }}</span>
      <span v-for="line in lines" :key="line" class="result__line a-num">{{ line }}</span>
      <template #actions>
        <AButton
          variant="ghost"
          size="sm"
          data-test="redemptions-result-close"
          @click="emit('close')"
          >{{ t('redemptions.close') }}</AButton
        >
      </template>
    </ABanner>
  </div>
</template>

<style scoped>
.result {
  border-radius: var(--radius-md);
}

.result__line {
  display: block;
  font-weight: var(--font-weight-regular);
}
</style>
