<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AIconButton, AModal, ASourceBadge, useFocusRecovery } from '@/shared/ui'
import type { Bid, Lot } from '@/shared/api/contract'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'
import { useCommand } from '../useCommand'
import { usePaidRemoval } from '../usePaidRemoval'
import { CodeConflict } from '@/shared/api/generated/dto'
import { sourceLabel } from '../sources'
import { isPaid } from '../paidBids'
import { useCapabilities } from '../useCapabilities'
import { useActorBadges } from '../useActorBadges'
import ActorBadge from './ActorBadge.vue'

/**
 * Every bid record of a lot (SPEC "Bid data model"): who put what in, and the remove action
 * for a single bid (`bid.remove`, M1-02). On a phone the message is under the name (PG-16): a
 * column of its own leaves no room for the amounts.
 */
const props = defineProps<{ lot: Lot | undefined; hideAmounts?: boolean; readonly?: boolean }>()
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
const fmt = useFormat()
const command = useCommand()
const { busy } = command
const removal = usePaidRemoval(command)
const caps = useCapabilities()
const badges = useActorBadges()

const wide = useMediaQuery('(min-width: 640px)')

/** The remove column: live, and the viewer may delete (M4-03). */
const canRemoveAny = computed(() => !props.readonly && caps.canCommand('bid.remove'))
/** A channel-point bid also needs refunds. */
function canRemove(bid: Bid): boolean {
  return canRemoveAny.value && caps.canCommand('bid.remove', { paid: isPaid(bid) })
}

const content = ref<HTMLElement>()
// A removed row takes its focused button with it: keep focus in the dialog (the next row's
// button, else the dialog itself) so Tab and Escape keep working (QA BUG-10).
useFocusRecovery(
  content,
  'tr[data-test="lot-bid"]',
  () => props.lot?.bids,
  () => content.value?.closest<HTMLElement>('[role="dialog"]'),
)

const bids = computed<Bid[]>(() => props.lot?.bids ?? [])
/**
 * The footer: the lot's total (always Σ of its bids, and present for every viewer), not a sum of
 * the rows, whose amounts a viewer without View amounts does not get (m4-design §6.3).
 */
const sum = computed(() => props.lot?.total ?? 0)
/** Per-bid cells masked: Hide amounts, or no View amounts. The total follows `hideAmounts`. */
const hideBidAmounts = computed(() => caps.hideBidAmounts(props.hideAmounts))

async function removeBid(bid: Bid) {
  if (busy.value) return
  if (!props.lot) return
  const lotId = props.lot.id
  // A channel-point bid (and all parts of a split one) asks Refund / Remove first (M3-05).
  await removal.remove(
    'bid.remove',
    { lotId, bidId: bid.id },
    { kind: 'lotBid', lotId, bidId: bid.id },
    { errors: { [CodeConflict]: t('lotBids.removeNegative') } },
  )
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('lotBids.title', { name: lot?.name ?? '' })"
    :description="t('lotBids.description', { records: fmt.count('bidRecords', bids.length) })"
    :close-label="t('lotBids.close')"
    size="lg"
    icon="users"
  >
    <div ref="content" class="lot-bids__content">
      <p v-if="bids.length === 0" class="lot-bids__empty">{{ t('lotBids.empty') }}</p>
      <div v-else class="lot-bids">
        <table class="lot-bids__table">
          <thead>
            <tr>
              <th scope="col">{{ t('lotBids.colNickname') }}</th>
              <th v-if="wide" scope="col">{{ t('lotBids.colMessage') }}</th>
              <th scope="col" class="lot-bids__num">{{ t('lotBids.colAmount') }}</th>
              <th scope="col">{{ t('lotBids.colTime') }}</th>
              <th v-if="canRemoveAny" scope="col">
                <span class="a-visually-hidden">{{ t('lotBids.colActions') }}</span>
              </th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="bid in bids" :key="bid.id" data-test="lot-bid">
              <td>
                <span class="lot-bids__who">
                  <strong>{{ bid.nickname }}</strong>
                  <ASourceBadge :source="bid.source" :label="sourceLabel(bid.source, t)" />
                  <ActorBadge :badge="badges.bid(bid.id)" />
                </span>
                <p v-if="!wide && bid.message" class="lot-bids__under">{{ bid.message }}</p>
              </td>
              <td v-if="wide" class="lot-bids__message">
                <span v-if="bid.message">{{ bid.message }}</span>
                <em v-else class="lot-bids__muted">{{ t('lotBids.noMessage') }}</em>
              </td>
              <td
                class="lot-bids__num a-num"
                :class="{ 'a-hidden-amount': hideBidAmounts || bid.amount === undefined }"
                data-test="lot-bid-amount"
              >
                {{
                  bid.amount === undefined ? maskedAmount : fmt.amount(bid.amount, hideBidAmounts)
                }}
              </td>
              <td class="lot-bids__muted a-num">{{ fmt.time(bid.createdAt) }}</td>
              <td v-if="canRemoveAny" class="lot-bids__actions">
                <AIconButton
                  v-if="canRemove(bid)"
                  icon="trash"
                  variant="ghost"
                  size="sm"
                  :label="t('lotBids.remove', { nickname: bid.nickname })"
                  :soft-disabled="busy"
                  data-test="lot-bid-remove"
                  @click="removeBid(bid)"
                />
              </td>
            </tr>
          </tbody>
          <tfoot>
            <tr>
              <th scope="row" :colspan="wide ? 2 : 1">{{ t('lotBids.sum') }}</th>
              <td
                class="lot-bids__num a-num"
                :class="{ 'a-hidden-amount': hideAmounts }"
                data-test="lot-bids-sum"
              >
                {{ fmt.amount(sum, hideAmounts) }}
              </td>
              <td :colspan="canRemoveAny ? 2 : 1" />
            </tr>
          </tfoot>
        </table>
      </div>
    </div>
  </AModal>
</template>

<style scoped>
.lot-bids {
  max-height: 60vh;
  position: relative;
  overflow: auto;
}

.lot-bids__table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--font-size-md);
}

.lot-bids__table th,
.lot-bids__table td {
  padding: var(--space-2);
  border-bottom: 1px solid var(--color-border);
  text-align: left;
  vertical-align: middle;
}

.lot-bids__table thead th {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.lot-bids__table tfoot th,
.lot-bids__table tfoot td {
  border-bottom: 0;
  font-weight: var(--font-weight-medium);
}

.lot-bids__who {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1-5);
}

.lot-bids__under {
  margin-top: var(--space-0-5);
  color: var(--color-text-2);
  overflow-wrap: anywhere;
}

.lot-bids__who strong {
  overflow-wrap: anywhere;
}

.lot-bids__message {
  max-width: 280px;
  overflow-wrap: anywhere;
}

.lot-bids__table .lot-bids__num {
  text-align: right;
  font-weight: var(--font-weight-medium);
}

.lot-bids__muted {
  color: var(--color-text-2);
}

.lot-bids__actions {
  width: 1%;
}

.lot-bids__empty {
  color: var(--color-text-2);
}
</style>
