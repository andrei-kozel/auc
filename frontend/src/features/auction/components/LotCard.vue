<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AChip, AConsoleLogo, AIcon, AMenu, type MenuItem } from '@/shared/ui'
import type { Lot } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { chipType } from '../auctionTypes'
import { contributorsOf } from '../derive'
import { draggingBid } from '../dragState'
import { paidCountOf } from '../paidBids'
import { useAuctionStore } from '../store'
import { useActorBadges } from '../useActorBadges'
import { useBidDrop } from '../useBidDrop'
import { useCapabilities } from '../useCapabilities'
import { useLotTypeText } from '../useLotTypes'
import ActorBadge from './ActorBadge.vue'
import ContributorsPopover from './ContributorsPopover.vue'

/**
 * A lot where the table has no room (M4-08, UX-04): the name on its own lines, then total, chance
 * and contributors; what the viewer may do with the lot is behind "⋯". Amounts and chances follow
 * `hideAmounts` (the streamer's Hide amounts, PD-15).
 */
export type LotAction =
  'bids' | 'rename' | 'pin' | 'addCost' | 'setAmount' | 'lock' | 'merge' | 'delete'

const props = defineProps<{
  lot: Lot
  readonly: boolean
  hideAmounts: boolean
  showChances: boolean
  showType: boolean
  leader: boolean
}>()
const emit = defineEmits<{ action: [id: LotAction]; dropBid: [bidId: string] }>()

const { t } = useI18n()
const fmt = useFormat()
const store = useAuctionStore()
const caps = useCapabilities()
const badges = useActorBadges()
const typeText = useLotTypeText(() => props.lot)
const { dropping, target } = useBidDrop(
  () => !props.readonly && caps.canCommand('queue.place'),
  (bidId) => emit('dropBid', bidId),
)

const badge = computed(() => badges.lot(props.lot.id))
const hasPaid = computed(() => paidCountOf(props.lot) > 0)
const contributors = computed(() => contributorsOf(props.lot))
/** Per-bid amounts (drop hint, per-person sums) masked; the total follows `hideAmounts`. */
const hideBidAmounts = computed(() => caps.hideBidAmounts(props.hideAmounts))
const chance = computed(() => store.chance(props.lot.id))
// Hidden amounts also hide chances: they reveal the standings (as in the table).
const chanceText = computed(() =>
  props.hideAmounts ? '•••' : chance.value === null ? '—' : `${fmt.pct(chance.value)}%`,
)

// What this viewer may do (M4-03); the bid list is a read and always offered. Deleting a lot with
// channel-point bids also needs refunds.
const menu = computed<MenuItem[]>(() => {
  const items: (MenuItem & { id: LotAction; can?: boolean })[] = [
    { id: 'bids', label: t('lots.bids'), icon: 'users', test: 'phone-lot-bids', can: true },
    {
      id: 'rename',
      label: t('lots.renameShort'),
      icon: 'pencil',
      test: 'phone-lot-rename',
      can: caps.canCommand('lot.rename'),
    },
    {
      id: 'pin',
      label: props.lot.pinned ? t('lots.unpinShort') : t('lots.pinShort'),
      icon: 'pin',
      test: 'phone-lot-pin',
      can: caps.canCommand('lot.pin'),
    },
    {
      id: 'addCost',
      label: t('lots.addCostShort'),
      icon: 'plus',
      test: 'phone-lot-add-cost',
      can: caps.canCommand('lot.addCost'),
    },
    {
      id: 'setAmount',
      label: t('lots.setAmountShort'),
      icon: 'coins',
      test: 'phone-lot-set-amount',
      can: caps.canCommand('lot.setAmount'),
    },
    {
      id: 'lock',
      label: props.lot.lockedBp === undefined ? t('lock.short') : t('lock.change'),
      icon: 'lock',
      test: 'phone-lot-lock',
      can: caps.canCommand('lot.lock'),
    },
    {
      id: 'merge',
      label: t('merge.open'),
      icon: 'split',
      test: 'phone-lot-merge',
      can: caps.canCommand('lot.merge') && store.lotCount > 1,
    },
    {
      id: 'delete',
      label: t('lots.delete'),
      icon: 'trash',
      danger: true,
      test: 'phone-lot-delete',
      can: caps.canCommand('lot.delete', { paid: hasPaid.value }),
    },
  ]
  return items
    .filter((item) => item.id === 'bids' || (!props.readonly && item.can))
    .map(({ id, label, icon, danger, test }) => ({ id, label, icon, danger, test }))
})
</script>

<template>
  <article
    class="lot-card"
    :class="{ 'lot-card--leader': leader, 'lot-card--drop': dropping }"
    :aria-label="`#${lot.number} ${lot.name}`"
    :data-lot-id="lot.id"
    :data-test="`phone-lot-${lot.number}`"
    v-on="target"
  >
    <div class="lot-card__main">
      <p class="lot-card__head">
        <AIcon
          v-if="leader"
          name="crown"
          :size="16"
          class="lot-card__mark"
          :label="t('lots.leader')"
        />
        <span class="lot-card__number a-num">#{{ lot.number }}</span>
        <span class="lot-card__name" data-testid="truncation-check" data-test="phone-lot-name">{{
          lot.name
        }}</span>
      </p>
      <div class="lot-card__facts">
        <span
          class="lot-card__total a-num"
          :class="{ 'a-hidden-amount': hideAmounts }"
          data-test="phone-lot-total"
          >{{ fmt.amount(lot.total, hideAmounts) }}</span
        >
        <span v-if="showChances" class="lot-card__chance a-num">
          <AIcon
            v-if="lot.lockedBp !== undefined"
            name="lock"
            :size="14"
            class="lot-card__locked"
            :label="t('lock.locked')"
          />
          <span class="a-visually-hidden">{{ t('lots.colChance') }}</span>
          <span data-test="phone-lot-chance">{{ chanceText }}</span>
        </span>
        <AIcon
          v-if="lot.pinned"
          name="pin"
          :size="14"
          class="lot-card__mark"
          :label="t('moderating.lots.pinned')"
        />
        <AConsoleLogo
          v-if="lot.exclusive"
          :console="lot.exclusive"
          :label="t(`lots.exclusive.${lot.exclusive}`)"
        />
        <AIcon
          v-if="hasPaid"
          name="coins"
          :size="14"
          class="lot-card__paid"
          :label="t('paidBids.lotMark')"
        />
        <AChip v-if="showType" :type="chipType(lot.type)" :title="typeText">{{ typeText }}</AChip>
        <ActorBadge v-if="badge" :badge="badge" />
        <span v-if="dropping && draggingBid" class="lot-card__drop-hint a-num">
          {{
            hideBidAmounts || draggingBid.amount === undefined
              ? t('lots.dropHereHidden')
              : t('lots.dropHere', { amount: fmt.num(draggingBid.amount) })
          }}
        </span>
        <span v-if="contributors.length" class="lot-card__contributors">
          <ContributorsPopover
            :lot-name="lot.name"
            :contributors="contributors"
            :hide-amounts="hideBidAmounts"
          />
        </span>
      </div>
    </div>
    <AMenu
      :items="menu"
      :label="t('lots.moreActions', { name: lot.name })"
      variant="ghost"
      size="md"
      data-test="phone-lot-more"
      @select="(id) => emit('action', id as LotAction)"
    />
  </article>
</template>

<style scoped>
.lot-card {
  display: flex;
  align-items: flex-start;
  gap: var(--space-1);
  min-width: 0;
  padding: var(--space-3) var(--space-1) var(--space-2) var(--space-3);
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-inner);
  background: var(--color-surface-2);
}

.lot-card--leader {
  border-color: var(--color-accent);
}

.lot-card--drop {
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
}

.lot-card__main {
  display: flex;
  flex: 1 1 0;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

/* Text, not a flex row: a long name's second line starts at the card's edge. */
.lot-card__head {
  overflow-wrap: anywhere;
}

.lot-card__head > .lot-card__mark {
  margin-inline-end: var(--space-1);
  vertical-align: -2px;
}

.lot-card__number {
  margin-inline-end: var(--space-1-5);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.lot-card__name {
  display: block;
  font-weight: var(--font-weight-medium);
}

.lot-card__facts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0 var(--space-2);
  min-height: var(--space-6);
}

.lot-card__total {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.lot-card__chance {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  color: var(--color-text-2);
}

.lot-card__mark {
  flex: none;
  color: var(--color-accent-fg);
}

.lot-card__locked {
  color: var(--color-warning);
}

.lot-card__paid {
  flex: none;
  color: var(--color-accent-2);
}

.lot-card__contributors {
  display: flex;
  min-width: 0;
  max-width: 100%;
  margin-inline-start: auto;
}

/* The nickname needs the room of its initials here. */
.lot-card__contributors :deep(.contrib__avatar) {
  display: none;
}

.lot-card__drop-hint {
  padding: 0 var(--space-2);
  border-radius: var(--radius-pill);
  background: var(--color-accent);
  color: var(--color-on-accent);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
}
</style>
