<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AIconButton, AInput, APopover } from '@/shared/ui'
import type { Lot } from '@/shared/api/contract'
import { useCommand } from '../useCommand'
import { useSettingsStore } from '@/features/settings/store'
import { useFormat } from '@/shared/i18n/format'
import { CodeConflict } from '@/shared/api/generated/dto'
import { checkAmount } from '../amountInput'
import { paidCountOf } from '../paidBids'
import { usePaidRemoval } from '../usePaidRemoval'
import { useCapabilities } from '../useCapabilities'

/** Per-lot menu: add cost, set total, bids, merge, delete (M1-02, M1-06). */
const props = defineProps<{ lot: Lot }>()
const emit = defineEmits<{ bids: []; merge: [] }>()

const { t } = useI18n()
const fmt = useFormat()
const settings = useSettingsStore()
const addCost = useCommand()
const setAmount = useCommand()
const remove = useCommand()
const removal = usePaidRemoval(remove)
const menuButton = ref<InstanceType<typeof AIconButton>>()
const caps = useCapabilities()

// What this viewer may do (M4-03); the bid list is a read and always offered. Deleting a lot with
// channel-point bids also needs refunds.
const canAddCost = computed(() => caps.canCommand('lot.addCost'))
const canSetAmount = computed(() => caps.canCommand('lot.setAmount'))
const canMerge = computed(() => caps.canCommand('lot.merge'))
const canDelete = computed(() =>
  caps.canCommand('lot.delete', { paid: paidCountOf(props.lot) > 0 }),
)

const open = ref(false)
const cost = ref('')
const total = ref('')
const costTried = ref(false)
const totalTried = ref(false)
const confirming = ref(false)

const costCheck = computed(() => checkAmount(cost.value, t, { min: 1, num: fmt.num }))
const totalCheck = computed(() => checkAmount(total.value, t, { min: 0, num: fmt.num }))

watch(open, (isOpen) => {
  if (!isOpen) return
  cost.value = ''
  // Hidden amounts: do not prefill the real total (QA BUG-12).
  total.value = settings.effectiveHideAmounts ? '' : String(props.lot.total)
  costTried.value = false
  totalTried.value = false
  confirming.value = false
})

async function submitCost(close: () => void) {
  costTried.value = true
  const amount = costCheck.value.value
  if (amount === undefined) return
  if (await addCost.run('lot.addCost', { lotId: props.lot.id, amount })) close()
}

async function submitTotal(close: () => void) {
  totalTried.value = true
  const amount = totalCheck.value.value
  if (amount === undefined) return
  const result = await setAmount.run(
    'lot.setAmount',
    { lotId: props.lot.id, amount },
    { errors: { [CodeConflict]: t('lots.setAmountNegative') } },
  )
  if (result) close()
}

async function deleteLot(close: () => void) {
  const lotId = props.lot.id
  /**
   * Before the paid-bids dialog opens: close this menu and focus its button. The dialog returns
   * focus to what was focused when it opened: make that this row's menu button (not the menu
   * item that is going away), so focus recovery of the lot table moves it to the next row once
   * this one is deleted (review N5).
   */
  const beforeAsk = async () => {
    close()
    await nextTick()
    ;(menuButton.value?.$el as HTMLElement | undefined)?.focus()
  }
  // Channel-point bids in the lot: the paid-bids dialog is the confirmation (M3-05).
  if (paidCountOf(props.lot) > 0) {
    await removal.remove(
      'lot.delete',
      { lotId },
      { kind: 'lot', lotId },
      { lotName: props.lot.name, beforeAsk },
    )
    return
  }
  if (!confirming.value) {
    confirming.value = true
    return
  }
  // A paid bid may have arrived since: the server then asks for the choice, and the dialog opens
  // with this menu closed, not behind it (review L31).
  const outcome = await removal.remove(
    'lot.delete',
    { lotId },
    { kind: 'lot', lotId },
    { lotName: props.lot.name, beforeAsk },
  )
  if (outcome.status !== 'failed') close()
}

function pick(close: () => void, event: 'bids' | 'merge') {
  close()
  if (event === 'bids') emit('bids')
  else emit('merge')
}
</script>

<template>
  <APopover
    v-model:open="open"
    :label="t('lots.actionsTitle', { number: lot.number })"
    placement="bottom-end"
    :width="300"
  >
    <template #trigger="{ toggle, triggerProps }">
      <AIconButton
        ref="menuButton"
        icon="sliders"
        variant="ghost"
        size="sm"
        :label="t('lots.moreActions', { name: lot.name })"
        v-bind="triggerProps"
        data-test="lot-actions"
        @click="toggle"
      />
    </template>
    <template #default="{ close }">
      <div class="lot-menu">
        <p class="a-text-label lot-menu__title">
          {{ t('lots.actionsTitle', { number: lot.number }) }}
        </p>
        <form
          v-if="canAddCost"
          class="lot-menu__row"
          novalidate
          data-test="lot-add-cost"
          @submit.prevent="submitCost(close)"
        >
          <div class="lot-menu__field">
            <AInput
              v-model="cost"
              :label="t('lots.addCostLabel')"
              :error="costTried ? costCheck.error : undefined"
              inputmode="numeric"
              numeric
              size="sm"
            />
          </div>
          <AButton
            type="submit"
            size="sm"
            variant="secondary"
            icon-start="plus"
            :loading="addCost.busy.value"
          >
            {{ t('lots.add') }}
          </AButton>
        </form>
        <form
          v-if="canSetAmount"
          class="lot-menu__row"
          novalidate
          data-test="lot-set-amount"
          @submit.prevent="submitTotal(close)"
        >
          <div class="lot-menu__field">
            <AInput
              v-model="total"
              :label="t('lots.setAmountLabel')"
              :hint="t('lots.setAmountHint')"
              :error="totalTried ? totalCheck.error : undefined"
              inputmode="numeric"
              numeric
              size="sm"
            />
          </div>
          <AButton type="submit" size="sm" variant="secondary" :loading="setAmount.busy.value">
            {{ t('lots.set') }}
          </AButton>
        </form>
        <div class="lot-menu__links">
          <AButton
            variant="ghost"
            size="sm"
            icon-start="users"
            data-test="lot-bids"
            @click="pick(close, 'bids')"
          >
            {{ t('lots.bids') }}
          </AButton>
          <AButton
            v-if="canMerge"
            variant="ghost"
            size="sm"
            icon-start="split"
            data-test="lot-merge"
            @click="pick(close, 'merge')"
          >
            {{ t('merge.open') }}
          </AButton>
        </div>
        <div v-if="canDelete" class="lot-menu__danger">
          <AButton
            :variant="confirming ? 'danger-solid' : 'danger'"
            size="sm"
            icon-start="trash"
            :loading="remove.busy.value"
            data-test="lot-delete"
            @click="deleteLot(close)"
          >
            {{ confirming ? t('lots.confirmDelete') : t('lots.delete') }}
          </AButton>
          <p v-if="confirming" class="lot-menu__hint">{{ t('lots.deleteHint') }}</p>
        </div>
      </div>
    </template>
  </APopover>
</template>

<style scoped>
.lot-menu {
  /* The popover sits in the end-aligned, nowrap actions cell. */
  white-space: normal;
  text-align: start;
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.lot-menu__title {
  color: var(--color-text-2);
}

.lot-menu__row {
  display: flex;
  align-items: flex-end;
  gap: var(--space-2);
}

.lot-menu__field {
  flex: 1 1 auto;
  min-width: 0;
}

.lot-menu__links {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
  padding-top: var(--space-2);
  border-top: 1px solid var(--color-border);
}

.lot-menu__danger {
  display: flex;
  flex-direction: column;
  gap: var(--space-1-5);
}

.lot-menu__hint {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}
</style>
