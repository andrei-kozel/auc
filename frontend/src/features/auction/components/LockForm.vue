<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AInput } from '@/shared/ui'
import type { Lot } from '@/shared/api/contract'
import { CodeInvalid } from '@/shared/api/contract'
import { useAuctionStore } from '../store'
import { useCommand } from '../useCommand'
import { bpToPercent, lockSumOk, percentToBp } from '../lock'

/**
 * Locks a lot's winning chance to a share (M1-07), in a popover of the table or a sheet of the
 * lot cards. Sends basis points; the server validates. With amounts hidden the field starts
 * empty: the current or locked share is a chance, and chances are hidden too (QA BUG-12).
 */
const props = defineProps<{ lot: Lot; hideAmounts?: boolean }>()
const emit = defineEmits<{ done: [] }>()

const { t } = useI18n()
const store = useAuctionStore()
const { run, busy } = useCommand()

const text = ref(initial())
const tried = ref(false)

const locked = computed(() => props.lot.lockedBp !== undefined)
const otherLocked = computed(() =>
  store.orderedLots.reduce(
    (sum, lot) => sum + (lot.id !== props.lot.id && lot.lockedBp !== undefined ? lot.lockedBp : 0),
    0,
  ),
)
const bp = computed(() => percentToBp(text.value))
const error = computed(() => {
  if (!tried.value) return undefined
  if (bp.value === undefined) return t('lock.invalid')
  if (!lockSumOk(otherLocked.value, bp.value)) return t('lock.sumTooHigh')
  return undefined
})

function initial(): string {
  if (props.hideAmounts) return ''
  if (props.lot.lockedBp !== undefined) return bpToPercent(props.lot.lockedBp)
  const chance = store.chance(props.lot.id)
  return chance === null ? '' : String(Math.round(chance * 100) / 100)
}

async function lock() {
  tried.value = true
  if (error.value || bp.value === undefined) return
  const result = await run(
    'lot.lock',
    { lotId: props.lot.id, lockedBp: bp.value },
    { errors: { [CodeInvalid]: t('lock.sumTooHigh') } },
  )
  if (result) emit('done')
}

async function unlock() {
  if (await run('lot.lock', { lotId: props.lot.id, lockedBp: null })) emit('done')
}
</script>

<template>
  <form class="lock" novalidate data-test="lock-form" @submit.prevent="lock">
    <p class="lock__description">{{ t('lock.description') }}</p>
    <AInput
      v-model="text"
      :label="t('lock.percent')"
      :error="error"
      inputmode="decimal"
      numeric
      size="sm"
      data-test="lock-percent"
    >
      <template #end>%</template>
    </AInput>
    <AButtonRow stack align="end">
      <AButton
        v-if="locked"
        variant="ghost"
        size="sm"
        :soft-disabled="busy"
        data-test="lock-unlock"
        @click="unlock"
      >
        {{ t('lock.unlock') }}
      </AButton>
      <AButton type="submit" size="sm" icon-start="lock" :loading="busy" data-test="lock-submit">
        {{ t('lock.lock') }}
      </AButton>
    </AButtonRow>
  </form>
</template>

<style scoped>
.lock {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.lock__description {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}
</style>
