<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AModal, useFocusRecovery } from '@/shared/ui'
import { MaxLotNameLength, type Lot } from '@/shared/api/contract'
import { CodeConflict } from '@/shared/api/generated/dto'
import { useFormat } from '@/shared/i18n/format'
import { checkAmount } from '../amountInput'
import { contributorsOf } from '../derive'
import { paidCountOf } from '../paidBids'
import { useAuctionStore } from '../store'
import { useCapabilities } from '../useCapabilities'
import { useCommand } from '../useCommand'
import { useFirstRows } from '../useFirstRows'
import { useTypesDiffer } from '../useLotTypes'
import { usePaidRemoval } from '../usePaidRemoval'
import ContributorList from './ContributorList.vue'
import LockForm from './LockForm.vue'
import LotCard, { type LotAction } from './LotCard.vue'
import PromptSheet from './PromptSheet.vue'

/**
 * The lots as cards (UX-04), for windows where the table does not fit. The cards come sorted and
 * filtered by the board; one set of dialogs serves them all.
 */
const props = defineProps<{
  lots: Lot[]
  showChances: boolean
  hideAmounts: boolean
  readonly: boolean
  /** A phone's cards: as low as the name allows, two in a row where there is room. */
  compact?: boolean
  /** Half a window (DT-06): one line per lot, like a row of the table. */
  line?: boolean
}>()
const emit = defineEmits<{
  dropBid: [lotId: string, bidId: string]
  bids: [lotId: string]
  merge: [lotId: string]
}>()

/** Cards drawn at once; more on request (an auction of 1,000 lots must not freeze a phone). */
const pageSize = 50

const { t } = useI18n()
const fmt = useFormat()
const store = useAuctionStore()
const showType = useTypesDiffer()
const command = useCommand()
const { run, busy } = command
const removal = usePaidRemoval(command)

const list = ref<HTMLElement>()
const limit = ref(pageSize)
const rows = useFirstRows(() => props.lots.slice(0, limit.value))
useFocusRecovery(list, 'article[data-lot-id]', () => props.lots)

type Sheet = Exclude<LotAction, 'bids' | 'pin' | 'merge'>
/** Kept open on an ended board: it only shows. */
const reads: Sheet[] = ['people']
const sheet = ref<{ kind: Sheet; lotId: string } | null>(null)
const lot = computed(() => (sheet.value ? store.live?.lots[sheet.value.lotId] : undefined))
/** The lot the closing sheet still names: its title must not change while it fades. */
const named = ref<Lot>()
watch(lot, (now) => {
  if (now) named.value = now
  else sheet.value = null
})
// The auction ended: nothing can be changed any more.
watch(
  () => props.readonly,
  (off) => {
    if (off && sheet.value && !reads.includes(sheet.value.kind)) sheet.value = null
  },
)
function shown(kind: Sheet) {
  return computed({
    get: () => sheet.value?.kind === kind,
    set: (on) => {
      if (!on && sheet.value?.kind === kind) sheet.value = null
    },
  })
}
const renaming = shown('rename')
const adding = shown('addCost')
const setting = shown('setAmount')
const locking = shown('lock')
const deleting = shown('delete')
const people = shown('people')

const caps = useCapabilities()
const contributors = computed(() => (named.value ? contributorsOf(named.value) : []))

const typed = ref('')
const addError = computed(() => checkAmount(typed.value, t, { min: 1, num: fmt.num }).error)
const setError = computed(() => checkAmount(typed.value, t, { min: 0, num: fmt.num }).error)

function act(target: Lot, action: LotAction) {
  const lotId = target.id
  if (action === 'bids') emit('bids', lotId)
  else if (action === 'merge') emit('merge', lotId)
  else if (action === 'pin') void run('lot.pin', { lotId, pinned: !target.pinned })
  // Channel-point bids in the lot: the paid-bids dialog is the confirmation (M3-05).
  else if (action === 'delete' && paidCountOf(target) > 0) void remove(target)
  else {
    typed.value = ''
    named.value = target
    sheet.value = { kind: action, lotId }
  }
}

/** Runs the open sheet's command and closes it once the server agreed. */
async function saving(work: Promise<unknown>) {
  const mine = sheet.value
  if ((await work) && sheet.value === mine) sheet.value = null
}

function rename(name: string) {
  const target = lot.value
  if (!target) return
  if (name === target.name) sheet.value = null
  else void saving(run('lot.rename', { lotId: target.id, name }))
}

function addCost(text: string) {
  typed.value = text
  const amount = checkAmount(text, t, { min: 1, num: fmt.num }).value
  if (amount === undefined || !lot.value) return
  void saving(run('lot.addCost', { lotId: lot.value.id, amount }))
}

function setAmount(text: string) {
  typed.value = text
  const amount = checkAmount(text, t, { min: 0, num: fmt.num }).value
  if (amount === undefined || !lot.value) return
  void saving(
    run(
      'lot.setAmount',
      { lotId: lot.value.id, amount },
      { errors: { [CodeConflict]: t('lots.setAmountNegative') } },
    ),
  )
}

async function remove(target: Lot) {
  const outcome = await removal.remove(
    'lot.delete',
    { lotId: target.id },
    { kind: 'lot', lotId: target.id },
    {
      lotName: target.name,
      errors: { [CodeConflict]: t('lots.setAmountNegative') },
      beforeAsk: () => {
        sheet.value = null
      },
    },
  )
  if (outcome.status !== 'failed') sheet.value = null
}
</script>

<template>
  <div
    ref="list"
    class="lot-cards"
    :class="{ 'lot-cards--compact': compact, 'lot-cards--line': line }"
    data-test="lot-cards"
  >
    <LotCard
      v-for="item in rows"
      :key="item.id"
      :lot="item"
      :readonly="readonly"
      :hide-amounts="hideAmounts"
      :show-chances="showChances"
      :show-type="showType"
      :leader="item.id === store.leaderId"
      :compact="compact"
      :line="line"
      @action="(id) => act(item, id)"
      @drop-bid="(bidId) => emit('dropBid', item.id, bidId)"
    />
    <AButton
      v-if="lots.length > limit"
      variant="secondary"
      block
      data-test="phone-lots-more"
      @click="limit += pageSize"
    >
      {{
        t('moderating.lots.showMore', { count: fmt.num(Math.min(pageSize, lots.length - limit)) })
      }}
    </AButton>

    <template v-if="named">
      <PromptSheet
        v-model:open="renaming"
        :title="t('lots.rename', { name: named.name })"
        :label="t('lots.renameLabel')"
        :submit-label="t('lots.save')"
        :initial="named.name"
        :maxlength="MaxLotNameLength"
        :busy="busy"
        @submit="rename"
      />
      <PromptSheet
        v-model:open="adding"
        :title="t('moderating.lots.addCost', { name: named.name })"
        :label="t('lots.addCostLabel')"
        :submit-label="t('lots.add')"
        numeric
        :error="addError"
        :busy="busy"
        @submit="addCost"
      />
      <PromptSheet
        v-model:open="setting"
        :title="t('lots.setAmountOf', { name: named.name })"
        :label="t('lots.setAmountLabel')"
        :hint="t('lots.setAmountHint')"
        :submit-label="t('lots.set')"
        :initial="hideAmounts ? '' : String(named.total)"
        numeric
        :error="setError"
        :busy="busy"
        @submit="setAmount"
      />
      <AModal
        v-model:open="people"
        :title="t('contributors.label', { name: named.name })"
        :description="fmt.count('contributors', contributors.length)"
        :close-label="t('tableTools.close')"
        size="sm"
      >
        <ContributorList
          :contributors="contributors"
          :hide-amounts="caps.hideBidAmounts(hideAmounts)"
        />
      </AModal>
      <AModal
        v-model:open="locking"
        :title="t('lock.open', { name: named.name })"
        :close-label="t('tableTools.close')"
        size="sm"
        initial-focus="input"
      >
        <LockForm :lot="named" :hide-amounts="hideAmounts" @done="locking = false" />
      </AModal>
      <AModal
        v-model:open="deleting"
        :title="t('lots.deleteTitle', { name: named.name })"
        :description="t('lots.deleteHint')"
        :close-label="t('tableTools.close')"
        icon="trash"
        icon-tone="danger"
        size="sm"
        :persistent="busy"
      >
        <template #footer>
          <AButtonRow stack align="end">
            <AButton variant="ghost" :disabled="busy" @click="deleting = false">{{
              t('lots.cancel')
            }}</AButton>
            <AButton
              variant="danger-solid"
              icon-start="trash"
              :loading="busy"
              data-test="phone-lot-confirm-delete"
              @click="remove(named)"
            >
              {{ t('lots.confirmDelete') }}
            </AButton>
          </AButtonRow>
        </template>
      </AModal>
    </template>
  </div>
</template>

<style scoped>
.lot-cards {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
}

/* A phone on its side, a small tablet: two cards side by side, read across. */
.lot-cards--compact {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 320px), 1fr));
}

.lot-cards--line {
  gap: 0;
}

.lot-cards--compact > .a-button {
  grid-column: 1 / -1;
}
</style>
