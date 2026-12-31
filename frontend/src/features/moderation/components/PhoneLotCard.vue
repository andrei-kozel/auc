<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AIcon, AIconButton } from '@/shared/ui'
import { MaxLotNameLength, type Lot } from '@/shared/api/contract'
import { CodeConflict } from '@/shared/api/generated/dto'
import { useFormat } from '@/shared/i18n/format'
import { useAuctionStore } from '@/features/auction/store'
import { useCommand } from '@/features/auction/useCommand'
import { usePaidRemoval } from '@/features/auction/usePaidRemoval'
import { useCapabilities } from '@/features/auction/useCapabilities'
import { paidCountOf } from '@/features/auction/paidBids'
import { checkAmount } from '@/features/auction/amountInput'
import PromptSheet from '@/features/auction/components/PromptSheet.vue'

/**
 * A lot on a phone (M4-08, m4-design §8): number, name, total and chance, and the lot actions
 * the viewer may use (rename, pin, add points, delete); the lot's bids open in a sheet.
 * Amounts and chances follow `hideAmounts` (the streamer's Hide amounts, PD-15).
 */
const props = defineProps<{
  lot: Lot
  readonly: boolean
  hideAmounts: boolean
  showChances: boolean
  leader: boolean
}>()
const emit = defineEmits<{ bids: [] }>()

const { t } = useI18n()
const fmt = useFormat()
const store = useAuctionStore()
const caps = useCapabilities()
const rename = useCommand()
const pin = useCommand()
const addCost = useCommand()
const remove = useCommand()
const removal = usePaidRemoval(remove)

const canRename = computed(() => !props.readonly && caps.canCommand('lot.rename'))
const canPin = computed(() => !props.readonly && caps.canCommand('lot.pin'))
const canAddCost = computed(() => !props.readonly && caps.canCommand('lot.addCost'))
const canDelete = computed(
  () => !props.readonly && caps.canCommand('lot.delete', { paid: paidCountOf(props.lot) > 0 }),
)

const chance = computed(() => store.chance(props.lot.id))
// Hidden amounts also hide chances: they reveal the standings (as on the board).
const chanceText = computed(() =>
  props.hideAmounts ? '•••' : chance.value === null ? '—' : `${fmt.pct(chance.value)}%`,
)

const renameOpen = ref(false)
const costOpen = ref(false)
const costText = ref('')
const costError = computed(() => checkAmount(costText.value, t, { min: 1, num: fmt.num }).error)
const confirmingDelete = ref(false)

async function saveName(name: string) {
  if (name === props.lot.name) {
    renameOpen.value = false
    return
  }
  if (await rename.run('lot.rename', { lotId: props.lot.id, name })) renameOpen.value = false
}

function togglePin() {
  void pin.run('lot.pin', { lotId: props.lot.id, pinned: !props.lot.pinned })
}

async function submitCost(text: string) {
  costText.value = text
  const amount = checkAmount(text, t, { min: 1, num: fmt.num }).value
  if (amount === undefined) return
  if (await addCost.run('lot.addCost', { lotId: props.lot.id, amount })) costOpen.value = false
}

async function deleteLot() {
  // Without channel-point bids the second tap confirms; with them the paid-bids dialog does.
  if (paidCountOf(props.lot) === 0 && !confirmingDelete.value) {
    confirmingDelete.value = true
    return
  }
  confirmingDelete.value = false
  await removal.remove(
    'lot.delete',
    { lotId: props.lot.id },
    { kind: 'lot', lotId: props.lot.id },
    { lotName: props.lot.name, errors: { [CodeConflict]: t('lots.setAmountNegative') } },
  )
}

function openCost() {
  costText.value = ''
  costOpen.value = true
}
</script>

<template>
  <article
    class="phone-lot"
    :class="{ 'phone-lot--leader': leader }"
    :aria-label="`#${lot.number} ${lot.name}`"
    :data-test="`phone-lot-${lot.number}`"
  >
    <div class="phone-lot__head">
      <span class="phone-lot__number a-num">#{{ lot.number }}</span>
      <span class="phone-lot__name" data-testid="truncation-check" data-test="phone-lot-name">{{
        lot.name
      }}</span>
      <AIcon
        v-if="lot.pinned"
        name="pin"
        :size="16"
        class="phone-lot__pinned"
        :label="t('moderating.lots.pinned')"
      />
    </div>
    <dl class="phone-lot__facts">
      <div>
        <dt>{{ t('lots.colTotal') }}</dt>
        <dd class="a-num" :class="{ 'a-hidden-amount': hideAmounts }" data-test="phone-lot-total">
          {{ fmt.amount(lot.total, hideAmounts) }}
        </dd>
      </div>
      <div v-if="showChances">
        <dt>{{ t('lots.colChance') }}</dt>
        <dd class="a-num" data-test="phone-lot-chance">{{ chanceText }}</dd>
      </div>
    </dl>
    <div class="phone-lot__actions">
      <AButton variant="secondary" data-test="phone-lot-bids" @click="emit('bids')">
        {{ t('lots.bids') }}
      </AButton>
      <AIconButton
        v-if="canRename"
        icon="pencil"
        size="lg"
        variant="ghost"
        :label="t('lots.rename', { name: lot.name })"
        :soft-disabled="rename.busy.value"
        data-test="phone-lot-rename"
        @click="renameOpen = true"
      />
      <AIconButton
        v-if="canPin"
        icon="pin"
        size="lg"
        variant="ghost"
        :pressed="lot.pinned"
        :label="t('lots.pin', { name: lot.name })"
        :soft-disabled="pin.busy.value"
        data-test="phone-lot-pin"
        @click="togglePin"
      />
      <AIconButton
        v-if="canAddCost"
        icon="plus"
        size="lg"
        variant="ghost"
        :label="t('moderating.lots.addCost', { name: lot.name })"
        :soft-disabled="addCost.busy.value"
        data-test="phone-lot-add-cost"
        @click="openCost"
      />
      <span class="phone-lot__spacer" />
      <AButton
        v-if="canDelete && confirmingDelete"
        variant="danger"
        :soft-disabled="remove.busy.value"
        data-test="phone-lot-confirm-delete"
        @click="deleteLot"
      >
        {{ t('lots.confirmDelete') }}
      </AButton>
      <AIconButton
        v-else-if="canDelete"
        icon="trash"
        size="lg"
        variant="ghost"
        :label="t('lots.delete')"
        :soft-disabled="remove.busy.value"
        data-test="phone-lot-delete"
        @click="deleteLot"
      />
    </div>

    <PromptSheet
      v-if="canRename"
      v-model:open="renameOpen"
      :title="t('lots.rename', { name: lot.name })"
      :label="t('lots.renameLabel')"
      :submit-label="t('lots.save')"
      :initial="lot.name"
      :maxlength="MaxLotNameLength"
      :busy="rename.busy.value"
      @submit="saveName"
    />
    <PromptSheet
      v-if="canAddCost"
      v-model:open="costOpen"
      :title="t('moderating.lots.addCost', { name: lot.name })"
      :label="t('lots.addCostLabel')"
      :submit-label="t('lots.add')"
      numeric
      :error="costError"
      :busy="addCost.busy.value"
      @submit="submitCost"
    />
  </article>
</template>

<style scoped>
.phone-lot {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
  padding: var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-inner);
  background: var(--color-surface-2);
}

.phone-lot--leader {
  border-color: var(--color-accent);
}

.phone-lot__head {
  display: flex;
  align-items: baseline;
  gap: var(--space-2);
}

.phone-lot__number {
  flex: none;
  color: var(--color-text-2);
}

.phone-lot__name {
  flex: 1 1 auto;
  min-width: 0;
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.phone-lot__pinned {
  flex: none;
  align-self: center;
  color: var(--color-accent-fg);
}

.phone-lot__facts {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-6);
  margin: 0;
}

.phone-lot__facts div {
  display: flex;
  align-items: baseline;
  gap: var(--space-1-5);
}

.phone-lot__facts dt {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.phone-lot__facts dd {
  margin: 0;
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.phone-lot__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1);
}

.phone-lot__spacer {
  flex: 1 1 auto;
}
</style>
