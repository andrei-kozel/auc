<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ABadge, AIcon, AMenu, type MenuItem } from '@/shared/ui'
import type { AuctionSummary } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useShortDate } from '@/shared/i18n/shortDate'
import { auctionTypeLabel, chipType } from '@/features/auction/auctionTypes'

/**
 * One ended auction on a phone (PG-11): name, winner and date. What the wide card shows besides
 * is on the auction's own page, one tap away; its public page and whether it is on it are in "⋯".
 */
const props = defineProps<{
  item: AuctionSummary
  hideAmounts: boolean
  /** The streamer's handle; empty: no public page to open. */
  handle: string
  /** A change of its visibility is on its way. */
  busy: boolean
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
  <li class="row" data-test="history-item">
    <div class="row__main">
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
        />{{ auctionTypeLabel(item.type, item.typeLabel, t)
        }}<template v-if="item.endedAt"> · {{ shortDate(item.endedAt) }}</template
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
    />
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
</style>
