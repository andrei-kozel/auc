<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AIconButton, AInput, APopover } from '@/shared/ui'
import type { Lot } from '@/shared/api/contract'
import { CodeInvalid } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useAuctionStore } from '../store'
import { useCommand } from '../useCommand'
import { bpToPercent, lockSumOk, percentToBp } from '../lock'

/**
 * Locks a lot's winning chance to a share (M1-07). Sends basis points; the server validates.
 * With amounts hidden the field starts empty: the current or locked share is a chance, and
 * chances are hidden too (QA BUG-12).
 */
const props = defineProps<{ lot: Lot; hideAmounts?: boolean }>()

const { t } = useI18n()
const fmt = useFormat()
const store = useAuctionStore()
const { run, busy } = useCommand()

const open = ref(false)
const text = ref('')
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
const label = computed(() =>
  locked.value && props.hideAmounts
    ? t('lock.openLockedHidden', { name: props.lot.name })
    : locked.value
      ? t('lock.openLocked', {
          name: props.lot.name,
          percent: fmt.pct((props.lot.lockedBp ?? 0) / 100),
        })
      : t('lock.open', { name: props.lot.name }),
)

watch(open, (isOpen) => {
  if (!isOpen) return
  tried.value = false
  if (props.hideAmounts) text.value = ''
  else if (props.lot.lockedBp !== undefined) text.value = bpToPercent(props.lot.lockedBp)
  else {
    const chance = store.chance(props.lot.id)
    text.value = chance === null ? '' : String(Math.round(chance * 100) / 100)
  }
})

async function lock(close: () => void) {
  tried.value = true
  if (error.value || bp.value === undefined) return
  const result = await run(
    'lot.lock',
    { lotId: props.lot.id, lockedBp: bp.value },
    { errors: { [CodeInvalid]: t('lock.sumTooHigh') } },
  )
  if (result) close()
}

async function unlock(close: () => void) {
  if (await run('lot.lock', { lotId: props.lot.id, lockedBp: null })) close()
}
</script>

<template>
  <APopover v-model:open="open" :label="t('lock.title')" placement="bottom-end" :width="300">
    <template #trigger="{ toggle, triggerProps }">
      <AIconButton
        icon="lock"
        variant="ghost"
        size="sm"
        class="lock__trigger"
        :class="{ 'lock__trigger--on': locked }"
        :label="label"
        :pressed="locked"
        v-bind="triggerProps"
        data-test="lot-lock"
        @click="toggle"
      />
    </template>
    <template #default="{ close }">
      <form class="lock" novalidate data-test="lock-form" @submit.prevent="lock(close)">
        <p class="lock__title">{{ t('lock.title') }}</p>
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
        <div class="lock__actions">
          <AButton
            v-if="locked"
            variant="ghost"
            size="sm"
            :soft-disabled="busy"
            data-test="lock-unlock"
            @click="unlock(close)"
          >
            {{ t('lock.unlock') }}
          </AButton>
          <AButton
            type="submit"
            size="sm"
            icon-start="lock"
            :loading="busy"
            data-test="lock-submit"
          >
            {{ t('lock.lock') }}
          </AButton>
        </div>
      </form>
    </template>
  </APopover>
</template>

<style scoped>
.lock__trigger--on {
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.lock {
  /* The popover sits in the end-aligned, nowrap actions cell. */
  white-space: normal;
  text-align: start;
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.lock__title {
  font-weight: var(--font-weight-semibold);
}

.lock__description {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.lock__actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
}
</style>
