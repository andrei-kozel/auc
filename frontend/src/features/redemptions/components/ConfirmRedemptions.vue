<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AModal } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import { totalOf, type RedemptionQuestion } from '../selection'

/**
 * Asks before Accept or Refund, which cannot be undone. For one redemption the question itself
 * names the viewer and the points; for several it says how many, for how much and whose.
 */
const props = defineProps<{ question: RedemptionQuestion; hideAmounts: boolean; busy: boolean }>()
const emit = defineEmits<{ confirm: []; cancel: [] }>()
const open = defineModel<boolean>('open', { required: true })

const { t } = useI18n()
const fmt = useFormat()

const rows = computed(() => props.question.rows)
const single = computed(() => (rows.value.length === 1 ? rows.value[0] : undefined))
const points = computed(() => t('redemptions.points', { n: fmt.num(totalOf(rows.value)) }))

const title = computed(() => {
  const { action } = props.question
  const one = single.value
  if (one)
    return props.hideAmounts
      ? t(`redemptions.confirmOneHidden.${action}`, { nickname: one.nickname })
      : t(`redemptions.confirmOne.${action}`, { nickname: one.nickname, points: points.value })
  const n = rows.value.length
  return t(`redemptions.confirmTitle.${action}`, { n: fmt.num(n) }, n)
})

/** What it was for, or whose they are: the first three names and how many more. */
const about = computed(() => {
  const one = single.value
  if (one)
    return [one.message || t('redemptions.noMessage'), one.auctionName].filter(Boolean).join(' · ')
  const names = [...new Set(rows.value.map((row) => row.nickname))]
  const shown = names.slice(0, names.length > 4 ? 3 : 4).join(', ')
  const more = names.length > 4 ? names.length - 3 : 0
  const who = more ? t('redemptions.namesMore', { names: shown, n: fmt.num(more) }) : shown
  return props.hideAmounts ? who : `${points.value} · ${who}`
})
</script>

<template>
  <AModal
    v-model:open="open"
    :title="title"
    :close-label="t('redemptions.close')"
    :icon="question.action === 'refund' ? 'undo' : 'check'"
    icon-tone="warning"
    :persistent="busy"
  >
    <div class="confirm" data-test="redemptions-confirm">
      <p class="confirm__about a-num" data-test="redemptions-about">{{ about }}</p>
      <p>{{ t(`redemptions.confirmHint.${question.action}`, rows.length) }}</p>
      <p v-if="question.left" class="a-num" data-test="redemptions-left">
        {{ t('redemptions.confirmLeft', { n: fmt.num(question.left) }, question.left) }}
      </p>
      <p class="confirm__final" role="note">{{ t('redemptions.final') }}</p>
    </div>
    <template #footer>
      <AButtonRow stack align="end">
        <AButton
          variant="ghost"
          :disabled="busy"
          data-test="redemptions-confirm-cancel"
          @click="emit('cancel')"
          >{{ t('redemptions.cancel') }}</AButton
        >
        <AButton :loading="busy" data-test="redemptions-confirm-submit" @click="emit('confirm')">
          {{ t(`redemptions.${question.action}`) }}
        </AButton>
      </AButtonRow>
    </template>
  </AModal>
</template>

<style scoped>
.confirm {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.confirm__about {
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.confirm__final {
  padding: var(--space-2-5) var(--space-3-5);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
  font-weight: var(--font-weight-medium);
}
</style>
