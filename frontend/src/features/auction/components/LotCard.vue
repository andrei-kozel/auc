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

/**
 * A lot where the table has no room (M4-08, UX-04): the name on the left, points and chance on the
 * right; what the viewer may do with the lot and who added to it are behind "⋯". On a phone
 * (`compact`, PG-01) it is a card and a long name takes the lines it needs; in half a window
 * (`line`, DT-06) one line of a list, and a long name is cut. Amounts and chances follow `hideAmounts` (the streamer's Hide amounts, PD-15).
 */
export type LotAction =
  'bids' | 'people' | 'rename' | 'pin' | 'addCost' | 'setAmount' | 'lock' | 'merge' | 'delete'

const props = defineProps<{
  lot: Lot
  readonly: boolean
  hideAmounts: boolean
  showChances: boolean
  showType: boolean
  leader: boolean
  compact?: boolean
  line?: boolean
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
/** Per-bid amounts (the drop hint) masked; the total follows `hideAmounts`. */
const hideBidAmounts = computed(() => caps.hideBidAmounts(props.hideAmounts))
const chance = computed(() => store.chance(props.lot.id))
// Hidden amounts also hide chances: they reveal the standings (as in the table).
const chanceText = computed(() =>
  props.hideAmounts ? '•••' : chance.value === null ? '—' : `${fmt.pct(chance.value)}%`,
)

/** "Contributors: kek +3": who added to the lot, the largest first. */
const peopleText = computed(() => {
  const [top, ...others] = contributors.value
  return [
    t('contributors.menu', { name: top?.nickname ?? '' }),
    others.length ? t('contributors.more', { count: others.length }) : '',
  ]
    .filter(Boolean)
    .join(' ')
})

// What this viewer may do (M4-03); the bid list is a read and always offered. Deleting a lot with
// channel-point bids also needs refunds.
const menu = computed<MenuItem[]>(() => {
  const items: (MenuItem & { id: LotAction; can?: boolean })[] = [
    {
      id: 'bids',
      label: t('lots.bids'),
      icon: 'coins',
      test: 'phone-lot-bids',
      can: true,
    },
    {
      id: 'people',
      label: peopleText.value,
      icon: 'users',
      test: 'phone-lot-people',
      can: contributors.value.length > 0,
    },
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
      icon: 'sliders',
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
    .filter((item) => item.can && (!props.readonly || ['bids', 'people'].includes(item.id)))
    .map(({ id, label, icon, danger, test }) => ({ id, label, icon, danger, test }))
})
</script>

<template>
  <article
    class="lot-card"
    :class="{
      'lot-card--leader': leader,
      'lot-card--drop': dropping,
      'lot-card--compact': compact,
      'lot-card--line': line,
    }"
    :aria-label="`#${lot.number} ${lot.name}`"
    :data-lot-id="lot.id"
    :data-test="`phone-lot-${lot.number}`"
    v-on="target"
  >
    <div class="lot-card__line">
      <div class="lot-card__about">
        <p
          class="lot-card__head"
          :title="line ? lot.name : undefined"
          data-testid="truncation-check"
        >
          <AIcon
            v-if="leader"
            name="crown"
            :size="16"
            class="lot-card__mark"
            :label="t('lots.leader')"
          />
          <span class="lot-card__number a-num">#{{ lot.number }}</span>
          <span class="lot-card__name" data-test="phone-lot-name">{{ lot.name }}</span>
          <AIcon
            v-if="lot.pinned"
            name="pin"
            :size="14"
            class="lot-card__sign lot-card__mark"
            :label="t('moderating.lots.pinned')"
          />
          <AConsoleLogo
            v-if="lot.exclusive"
            :console="lot.exclusive"
            class="lot-card__sign"
            :label="t(`lots.exclusive.${lot.exclusive}`)"
          />
          <AIcon
            v-if="hasPaid"
            name="coins"
            :size="14"
            class="lot-card__sign lot-card__paid"
            :label="t('paidBids.lotMark')"
          />
        </p>
        <AChip v-if="showType" :type="chipType(lot.type)" :title="typeText">{{ typeText }}</AChip>
        <ActorBadge v-if="badge" :badge="badge" />
      </div>
      <span v-if="dropping && draggingBid" class="lot-card__drop-hint a-num">
        {{
          hideBidAmounts || draggingBid.amount === undefined
            ? t('lots.dropHereHidden')
            : t('lots.dropHere', { amount: fmt.num(draggingBid.amount) })
        }}
      </span>
      <div class="lot-card__sum a-num">
        <span
          class="lot-card__total"
          :class="{ 'a-hidden-amount': hideAmounts }"
          data-test="phone-lot-total"
          >{{ fmt.amount(lot.total, hideAmounts) }}</span
        >
        <span v-if="showChances" class="lot-card__chance">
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
  align-items: center;
  min-width: 0;
  padding: var(--space-1) 0 var(--space-1) var(--space-3);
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

.lot-card__line {
  display: flex;
  flex: 1 1 0;
  align-items: center;
  gap: var(--space-2-5);
  min-width: 0;
}

.lot-card__about {
  display: flex;
  flex: 1 1 0;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--space-0-5);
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
  font-weight: var(--font-weight-medium);
}

.lot-card__mark {
  flex: none;
  color: var(--color-accent-fg);
}

.lot-card__sign {
  flex: none;
  margin-inline-start: var(--space-1-5);
  vertical-align: -2px;
}

.lot-card__paid {
  color: var(--color-accent-2);
}

.lot-card__sum {
  display: flex;
  flex: none;
  flex-direction: column;
  align-items: flex-end;
}

.lot-card__total {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-heading);
}

.lot-card__chance {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.lot-card__locked {
  color: var(--color-warning);
}

.lot-card__drop-hint {
  flex: none;
  padding: 0 var(--space-2);
  border-radius: var(--radius-pill);
  background: var(--color-accent);
  color: var(--color-on-accent);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
}

/* One line: the same height, order and lines between as the table's rows. */
.lot-card--line {
  padding: 0 0 0 var(--space-2);
  border: 0;
  border-bottom: var(--border-width) solid var(--color-border);
  border-radius: 0;
  background: none;
}

.lot-card--line:hover {
  background: var(--color-surface-2);
}

.lot-card--line.lot-card--leader,
.lot-card--line.lot-card--drop {
  border-radius: var(--radius-control);
  background: var(--color-accent-soft);
}

.lot-card--line .lot-card__line {
  min-height: 45px;
}

.lot-card--line .lot-card__about {
  flex-direction: row;
  align-items: center;
  gap: var(--space-2);
}

.lot-card--line .lot-card__head {
  display: flex;
  align-items: center;
  min-width: 0;
}

.lot-card--line .lot-card__number {
  flex: none;
}

.lot-card--line .lot-card__name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.lot-card--line .lot-card__about > .a-chip {
  flex: 0 1 auto;
  min-width: 56px;
}

.lot-card--line .lot-card__sum {
  flex-direction: row;
  align-items: center;
  gap: var(--space-2);
}

.lot-card--line .lot-card__total {
  font-family: inherit;
  font-size: var(--font-size-lg);
}

.lot-card--line .lot-card__chance {
  justify-content: flex-end;
  min-width: 54px;
}
</style>
