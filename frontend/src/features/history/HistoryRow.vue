<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ABadge, AIcon, AMenu, type MenuItem } from '@/shared/ui'
import type { AuctionSummary } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useShortDate } from '@/shared/i18n/shortDate'
import { methodText } from '@/shared/lib/winnerMethod'
import { auctionTypeLabel, chipType } from '@/features/auction/auctionTypes'
import { winnerChances } from './winnerFacts'

/**
 * One ended auction. On a phone (PG-11): name, winner and date; the rest is on the auction's own
 * page, one tap away. `wide` (DT-05): one line with the counts too, in columns of the list's grid
 * (two lines where they do not fit). Its public page and whether it is on it are in "⋯", with
 * what the line cuts and how the winner was picked.
 */
const props = defineProps<{
  item: AuctionSummary
  hideAmounts: boolean
  /** The streamer's handle; empty: no public page to open. */
  handle: string
  /** A change of its visibility is on its way. */
  busy: boolean
  wide?: boolean
}>()
const emit = defineEmits<{ hide: [hidden: boolean] }>()

const { t } = useI18n()
const fmt = useFormat()
const shortDate = useShortDate()

const winner = computed(() => {
  const won = props.item.winner
  if (!won?.lotName) return ''
  return props.hideAmounts
    ? won.lotName
    : t('history.winnerShort', { name: won.lotName, amount: fmt.num(won.total) })
})
const type = computed(() => auctionTypeLabel(props.item.type, props.item.typeLabel, t))
/** "Wheel · Chance 31.25%" */
const method = computed(() => {
  const won = props.item.winner
  if (!won?.lotName) return ''
  const chance = props.hideAmounts ? undefined : winnerChances(won)?.chance
  return [
    methodText(won.method, t),
    ...(chance === undefined ? [] : [t('history.chance', { chance: fmt.pct(chance) })]),
  ].join(' · ')
})
const counts = computed(() =>
  t('history.counts', {
    lots: fmt.count('lots', props.item.lotCount ?? 0),
    bids: fmt.count('bids', props.item.bidCount ?? 0),
    total: fmt.amount(props.item.total ?? 0, props.hideAmounts),
  }),
)
const actions = computed<MenuItem[]>(() => [
  ...(props.handle && !props.item.hidden
    ? [
        {
          id: 'view',
          label: t('history.viewPublic'),
          icon: 'external-link' as const,
          test: 'history-menu-public',
        },
      ]
    : []),
  {
    id: 'hide',
    label: props.item.hidden ? t('history.showPublic') : t('history.hidePublic'),
    icon: props.item.hidden ? ('globe' as const) : ('eye-off' as const),
    disabled: props.busy,
    test: 'history-menu-hide',
  },
])

function act(id: string) {
  if (id === 'hide') emit('hide', !props.item.hidden)
  else window.open(`/@${props.handle}/auctions/${props.item.id}`, '_blank', 'noopener')
}
</script>

<template>
  <li class="row" :class="{ 'row--wide': wide }" data-test="history-item">
    <template v-if="wide">
      <div class="row__title">
        <span
          class="row__dot"
          :style="{ background: `var(--color-type-${chipType(item.type)})` }"
          aria-hidden="true"
        />
        <h2 class="row__name row__cut" data-testid="truncation-check" :title="item.name">
          <RouterLink :to="{ name: 'history-result', params: { id: item.id } }" class="row__link">{{
            item.name
          }}</RouterLink>
        </h2>
        <ABadge v-if="item.hidden" size="sm" data-test="history-hidden">{{
          t('history.hidden')
        }}</ABadge>
      </div>
      <p class="row__when a-num">
        <span class="row__type row__cut" :title="type">{{ type }}</span>
        <span v-if="item.endedAt" class="row__date">{{ shortDate(item.endedAt) }}</span>
      </p>
      <p v-if="winner" class="row__won a-num" :title="winner" data-test="history-winner">
        <span class="a-visually-hidden">{{ t('history.winnerLabel') }}: </span>
        <span class="row__cut">{{ item.winner?.lotName }}</span>
        <span v-if="!hideAmounts" class="row__points"
          >&nbsp;· {{ t('public.points', { n: fmt.num(item.winner?.total ?? 0) }) }}</span
        >
      </p>
      <p v-else class="row__won row__won--none">{{ t('history.noWinner') }}</p>
      <p class="row__counts a-num" data-test="history-counts">{{ counts }}</p>
    </template>
    <div v-else class="row__main">
      <h2 class="row__name" data-testid="truncation-check">
        <RouterLink :to="{ name: 'history-result', params: { id: item.id } }" class="row__link">{{
          item.name
        }}</RouterLink>
      </h2>
      <p v-if="winner" class="row__winner a-num" data-test="history-winner">
        <AIcon name="trophy" :size="14" class="row__trophy" :label="t('history.winnerLabel')" />{{
          winner
        }}
      </p>
      <p class="row__facts a-num">
        <span
          class="row__dot"
          :style="{ background: `var(--color-type-${chipType(item.type)})` }"
          aria-hidden="true"
        />{{ type }}<template v-if="item.endedAt"> · {{ shortDate(item.endedAt) }}</template
        ><template v-if="!winner"> · {{ t('history.noWinner') }}</template>
        <ABadge v-if="item.hidden" size="sm" icon="eye-off" data-test="history-hidden">{{
          t('history.hidden')
        }}</ABadge>
      </p>
    </div>
    <AMenu
      class="row__menu"
      variant="ghost"
      :items="actions"
      :label="t('history.more', { name: item.name })"
      data-test="history-more-actions"
      @select="act"
    >
      <template v-if="wide" #head>
        <strong class="row__whole">{{ item.name }}</strong>
        <span class="row__about">{{ type }}</span>
        <span v-if="winner" class="row__about a-num"
          >{{ winner }}<br /><span data-test="history-method">{{ method }}</span></span
        >
      </template>
    </AMenu>
  </li>
</template>

<style scoped>
.row {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2-5) var(--space-1) var(--space-2-5) var(--space-4);
}

.row + .row {
  border-top: var(--border-width) solid var(--color-border);
}

.row__main {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: var(--space-0-5);
  min-width: 0;
}

.row__name {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.row__link {
  color: var(--color-text);
  text-decoration: none;
}

/* The whole row is the link, except the menu; the link stays its only focus stop. */
.row__link::after {
  content: '';
  position: absolute;
  inset: 0;
}

.row__winner {
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.row__trophy {
  margin-inline-end: var(--space-1-5);
  color: var(--color-accent-fg);
  vertical-align: -2px;
}

.row__facts {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
  overflow-wrap: anywhere;
}

.row__dot {
  display: inline-block;
  width: var(--space-2);
  height: var(--space-2);
  margin-inline-end: var(--space-1-5);
  border-radius: 50%;
}

.row__menu {
  position: relative;
  z-index: var(--z-raised);
}

.row__whole,
.row__about {
  overflow-wrap: anywhere;
}

.row__about {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

/* ── one line on a wide screen: the columns are the list's (HistoryListView) ── */
.row--wide {
  display: grid;
  grid-column: 1 / -1;
  grid-template-columns: inherit;
  grid-template-columns: subgrid;
  align-items: center;
  gap: 0 var(--space-4);
  min-height: 56px;
  padding: var(--space-1) var(--space-1-5) var(--space-1) var(--space-5);
}

.row--wide:hover {
  background: var(--color-surface-2);
}

/* The link is cut with its text: the row shows its focus. */
.row--wide:has(.row__link:focus-visible) {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: calc(-1 * var(--focus-ring-width));
}

.row--wide .row__link:focus-visible {
  outline: none;
}

.row__title {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.row__title > .row__dot {
  flex: none;
  margin: 0;
}

.row__cut {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* A long name is cut, the points after it are not. */
.row__won {
  display: flex;
  min-width: 0;
}

.row__points {
  flex: none;
  white-space: nowrap;
}

.row__when,
.row__counts,
.row__won--none {
  color: var(--color-text-2);
}

.row__when,
.row__counts {
  font-size: var(--font-size-md);
  white-space: nowrap;
}

.row--wide > .row__menu {
  grid-column: -2;
}

@media (min-width: 1200px) {
  .row__when {
    display: contents;
    color: var(--color-text-2);
  }

  .row__type,
  .row__date {
    color: var(--color-text-2);
    font-size: var(--font-size-md);
  }

  .row__counts {
    text-align: end;
  }
}

/* The date under the name and the counts under the winner. */
@media (max-width: 1199px) {
  .row__when {
    display: flex;
    grid-area: 2 / 1;
    padding-inline-start: var(--space-4);
  }

  .row__date {
    flex: none;
    white-space: pre;
  }

  .row__date::before {
    content: ' · ';
  }

  .row__won {
    grid-area: 1 / 2;
  }

  .row__counts {
    grid-area: 2 / 2;
  }

  .row--wide > .row__menu {
    grid-row: 1 / 3;
  }
}
</style>
