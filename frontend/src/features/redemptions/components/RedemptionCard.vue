<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ACheckbox, AIcon } from '@/shared/ui'
import type { Redemption } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useShortDate } from '@/shared/i18n/shortDate'
import { stateText, twitchText } from '../wording'

/**
 * One redemption where the table has no room (PG-03): who, for what, how many points and how it
 * stands. A tap on the text shows it in full, with what happened and a link to the auction.
 */
const props = defineProps<{ row: Redemption; hideAmounts: boolean }>()
const selected = defineModel<boolean>('selected', { required: true })

const { t } = useI18n()
const fmt = useFormat()
const shortDate = useShortDate()
const open = ref(false)
const moreId = useId()

const state = computed(() => stateText(props.row, t))
const twitch = computed(() => twitchText(props.row, t))
/** How it stands, in one word; for one that never reached an auction, what happened to it. */
const standing = computed(() =>
  props.row.state === 'delivered' ? twitch.value.status : state.value,
)
</script>

<template>
  <li class="card" :class="{ 'card--selected': selected }" data-test="redemption-row">
    <ACheckbox v-model="selected" class="card__check" data-test="redemption-select"
      ><span class="a-visually-hidden">{{
        t('redemptions.selectRow', { nickname: row.nickname })
      }}</span></ACheckbox
    >
    <button
      type="button"
      class="card__open"
      :aria-expanded="open"
      :aria-controls="open ? moreId : undefined"
      data-test="redemption-open"
      @click="open = !open"
    >
      <span class="card__text" :class="{ 'card__text--open': open }">
        <span class="card__name">{{ row.nickname }}</span>
        <span class="card__message" :class="{ 'card__message--none': !row.message }">{{
          row.message || t('redemptions.noMessage')
        }}</span>
        <span class="card__facts a-num"
          ><span data-test="redemption-standing">{{ standing }}</span> ·
          {{ shortDate(row.receivedAt)
          }}<template v-if="row.auctionName"> · {{ row.auctionName }}</template></span
        >
        <span v-if="twitch.error" class="card__error" data-test="redemption-error">{{
          twitch.error
        }}</span>
      </span>
      <span class="card__side">
        <span
          class="card__amount a-num"
          :class="{ 'a-hidden-amount': hideAmounts }"
          data-test="redemption-amount"
          >{{ fmt.amount(row.amount, hideAmounts) }}</span
        >
        <AIcon
          name="chevron-down"
          :size="16"
          class="card__chevron"
          :class="{ 'card__chevron--open': open }"
        />
      </span>
    </button>
    <dl v-if="open" :id="moreId" class="card__more" data-test="redemption-more">
      <dt>{{ t('redemptions.colTime') }}</dt>
      <dd class="a-num">{{ fmt.dateTime(row.receivedAt) }}</dd>
      <dt>{{ t('redemptions.colState') }}</dt>
      <dd data-test="redemption-state">{{ state }}</dd>
      <dt>{{ t('redemptions.colTwitch') }}</dt>
      <dd data-test="redemption-twitch">{{ twitch.status }}</dd>
      <template v-if="row.auctionId">
        <dt>{{ t('redemptions.colAuction') }}</dt>
        <dd>
          <RouterLink
            :to="`/history/${row.auctionId}`"
            class="card__link"
            data-test="redemption-auction"
            >{{ row.auctionName || '—' }}</RouterLink
          >
        </dd>
      </template>
    </dl>
  </li>
</template>

<style scoped>
.card {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  border-top: var(--border-width) solid var(--color-border);
}

.card:first-child {
  border-top: 0;
}

.card--selected {
  margin-inline: calc(-1 * var(--space-2));
  padding-inline: var(--space-2);
  border-radius: var(--radius-sm);
  background: var(--color-surface-2);
}

/* Beside the first lines, also when a long message is open. */
.card__check {
  align-items: center;
  align-self: start;
  margin-top: var(--space-2-5);
}

.card__open {
  display: flex;
  gap: var(--space-3);
  min-width: 0;
  padding: var(--space-2) 0;
  border: 0;
  border-radius: var(--radius-sm);
  background: none;
  color: inherit;
  font: inherit;
  text-align: start;
  cursor: pointer;
}

.card__text {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  min-width: 0;
}

.card__name,
.card__message {
  display: -webkit-box;
  overflow: hidden;
  overflow-wrap: anywhere;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  line-clamp: 2;
}

.card__text--open > .card__name,
.card__text--open > .card__message {
  -webkit-line-clamp: none;
  line-clamp: none;
}

.card__message {
  white-space: pre-line;
}

.card__name {
  font-weight: var(--font-weight-medium);
}

.card__message {
  font-size: var(--font-size-md);
}

.card__message--none {
  color: var(--color-text-2);
}

.card__facts {
  overflow: hidden;
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.card__error {
  color: var(--color-danger);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.card__side {
  display: flex;
  flex: none;
  flex-direction: column;
  align-items: flex-end;
  justify-content: space-between;
}

.card__amount {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
}

.card__chevron {
  color: var(--color-text-2);
  transition: transform var(--duration-fast) var(--ease-standard);
}

.card__chevron--open {
  transform: rotate(180deg);
}

.card__more {
  display: grid;
  grid-column: 2;
  grid-template-columns: fit-content(40%) minmax(0, 1fr);
  gap: var(--space-1-5) var(--space-3);
  align-items: baseline;
  margin: 0;
  padding: var(--space-1) 0 var(--space-3);
  font-size: var(--font-size-md);
}

.card__more dt {
  color: var(--color-text-2);
}

.card__more dd {
  margin: 0;
  overflow-wrap: anywhere;
}

.card__link {
  display: inline-flex;
  align-items: center;
  min-height: var(--touch-target-min);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}
</style>
