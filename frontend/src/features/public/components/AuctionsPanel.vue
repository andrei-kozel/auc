<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ABanner, AButton, AChip, AEmptyState, AIcon, AInput, ASkeleton } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeNicknamesHidden, type PublicAuctionSummary } from '@/shared/api/generated/dto'
import { MaxNicknameLength } from '@/shared/api/contract'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useFormat } from '@/shared/i18n/format'
import { auctionTypeLabel, chipType } from '@/features/auction/auctionTypes'
import { publicApi, type AuctionFilters } from '../api'
import { MaxRangeDays, bpToPercent, daysBetween, durationText, methodText } from '../format'
import TypeFilter from './TypeFilter.vue'

/**
 * M5-01: the streamer's ended auctions, newest first, with type, date and nickname filters. On one
 * line with the types are the nickname and a button for the dates (DT-19); where there is no room,
 * both open from "Search" (PG-04). What is searched for in closed fields stands above the list as
 * labels that can be removed.
 */
const props = defineProps<{ handle: string; showNicknames: boolean }>()
/** The first answer is on the screen. */
const emit = defineEmits<{ shown: [] }>()

const { t } = useI18n()
const fmt = useFormat()

const type = ref('')
const from = ref('')
const to = ref('')
/** What the nickname box holds; `nickname` is what was last searched. */
const nicknameText = ref('')
const nickname = ref('')

const items = shallowRef<PublicAuctionSummary[]>([])
const cursor = ref<string | undefined>()
const status = ref<'loading' | 'ready' | 'error'>('loading')
const failure = ref('')
const nicknamesOff = ref(false)
const loadingMore = ref(false)
const moreFailure = ref('')

const rangeError = computed(() => {
  if (from.value && to.value) {
    const days = daysBetween(from.value, to.value)
    if (days < 0) return t('public.filters.rangeReversed')
    if (days > MaxRangeDays) return t('public.filters.rangeTooLong', { days: MaxRangeDays })
  }
  return ''
})

const filters = computed<AuctionFilters>(() => ({
  type: type.value || undefined,
  from: from.value || undefined,
  to: to.value || undefined,
  nickname: props.showNicknames ? nickname.value || undefined : undefined,
}))
const filtered = computed(() =>
  Boolean(type.value || from.value || to.value || (props.showNicknames && nickname.value)),
)

let request: AbortController | undefined
let told = false

async function load() {
  if (rangeError.value) return
  request?.abort()
  const mine = new AbortController()
  request = mine
  status.value = 'loading'
  nicknamesOff.value = false
  moreFailure.value = ''
  try {
    const page = await publicApi.auctions(props.handle, filters.value, mine.signal)
    if (request !== mine) return
    items.value = page.items ?? []
    cursor.value = page.nextCursor || undefined
    status.value = 'ready'
  } catch (error) {
    if (request !== mine || mine.signal.aborted) return
    if (isApiError(error, CodeNicknamesHidden)) {
      // The streamer switched nicknames off since the page loaded.
      nicknamesOff.value = true
      items.value = []
      cursor.value = undefined
      status.value = 'ready'
      return
    }
    failure.value = apiErrorMessage(error, t)
    status.value = 'error'
  } finally {
    if (request === mine && !told) {
      told = true
      void nextTick(() => emit('shown'))
    }
  }
}

async function loadMore() {
  if (!cursor.value || loadingMore.value) return
  const mine = request
  loadingMore.value = true
  moreFailure.value = ''
  try {
    const page = await publicApi.auctions(
      props.handle,
      { ...filters.value, cursor: cursor.value },
      mine?.signal,
    )
    if (request !== mine) return
    items.value = [...items.value, ...(page.items ?? [])]
    cursor.value = page.nextCursor || undefined
  } catch (error) {
    if (request === mine) moreFailure.value = apiErrorMessage(error, t)
  } finally {
    loadingMore.value = false
  }
}

watch(
  () => [props.handle, type.value, from.value, to.value, nickname.value] as const,
  () => void load(),
  { immediate: true },
)

const searchId = useId()
const searchOpen = ref(false)
const searchButton = ref<InstanceType<typeof AButton>>()

/** Closes the fields; the focus goes to the button they came from. */
function closeSearch() {
  searchOpen.value = false
  const button = searchButton.value?.$el as HTMLElement | undefined
  button?.focus()
}

function find() {
  nickname.value = nicknameText.value.trim().slice(0, MaxNicknameLength)
  // On a wide screen the nickname stays in view, and the focus in it.
  if (!rangeError.value && !window.matchMedia?.('(min-width: 900px)').matches) closeSearch()
}

/** A `YYYY-MM-DD` as that day everywhere, not the day before west of Greenwich. */
const day = (value: string) => fmt.date(`${value}T00:00`)

/** The dates and the nickname in force; the type shows in its own row. */
const active = computed(() => {
  const labels: { id: 'dates' | 'nickname'; text: string }[] = []
  if ((from.value || to.value) && !rangeError.value) {
    const text =
      from.value && to.value
        ? `${day(from.value)} – ${day(to.value)}`
        : from.value
          ? `${t('public.filters.from')} ${day(from.value)}`
          : `${t('public.filters.to')} ${day(to.value)}`
    labels.push({ id: 'dates', text })
  }
  if (props.showNicknames && nickname.value) labels.push({ id: 'nickname', text: nickname.value })
  return labels
})

function removeFilter(id: 'dates' | 'nickname') {
  if (id === 'dates') from.value = to.value = ''
  else nicknameText.value = nickname.value = ''
  closeSearch()
}

function clearFilters() {
  type.value = ''
  from.value = ''
  to.value = ''
  nicknameText.value = ''
  nickname.value = ''
  closeSearch()
}

onBeforeUnmount(() => {
  request?.abort()
  request = undefined
})

function winnerName(item: PublicAuctionSummary): string {
  if (!item.winner) return ''
  return item.winner.nameHidden ? t('public.nameHidden') : item.winner.name
}
</script>

<template>
  <div class="auctions">
    <form
      class="auctions__filters"
      role="search"
      :aria-label="t('public.filters.label')"
      @submit.prevent="find"
      @keydown.esc="searchOpen && closeSearch()"
    >
      <div class="auctions__top">
        <TypeFilter v-model="type" class="auctions__types" :label="t('public.filters.type')" />
        <AButton
          ref="searchButton"
          variant="secondary"
          icon-start="search"
          class="auctions__toggle"
          :aria-expanded="searchOpen"
          :aria-controls="searchId"
          data-test="filter-search"
          @click="searchOpen = !searchOpen"
          ><span class="auctions__narrow">{{ t('public.filters.search') }}</span
          ><span class="auctions__wide">{{ t('public.filters.dates') }}</span></AButton
        >
      </div>
      <div
        :id="searchId"
        class="auctions__fields"
        :class="{ 'auctions__fields--open': searchOpen }"
        data-test="filter-fields"
      >
        <div class="auctions__dates" role="group" :aria-labelledby="`${searchId}-utc`">
          <AInput
            v-model="from"
            type="date"
            size="sm"
            :label="t('public.filters.from')"
            data-test="filter-from"
          />
          <AInput
            v-model="to"
            type="date"
            size="sm"
            :label="t('public.filters.to')"
            :error="rangeError || undefined"
            data-test="filter-to"
          />
          <p :id="`${searchId}-utc`" class="auctions__utc" data-test="filter-utc">
            {{ t('public.filters.utc') }}
          </p>
        </div>
        <div v-if="showNicknames" class="auctions__nick">
          <AInput
            v-model="nicknameText"
            type="search"
            size="sm"
            icon-start="search"
            :label="t('public.filters.nickname')"
            :placeholder="t('public.filters.nicknamePlaceholder')"
            :maxlength="MaxNicknameLength"
            :hint="t('public.filters.nicknameHint')"
            data-test="filter-nickname"
          />
        </div>
        <AButton
          type="submit"
          variant="secondary"
          size="sm"
          class="auctions__find"
          :class="{ 'auctions__find--dates': !showNicknames }"
          data-test="filter-find"
          >{{ t('public.filters.find') }}</AButton
        >
      </div>
      <div
        v-if="filtered"
        class="auctions__active"
        :class="{ 'auctions__active--type': active.length === 0 }"
        data-test="filter-active"
      >
        <AChip
          v-for="label in active"
          :key="label.id"
          :class="`auctions__label--${label.id}`"
          :remove-label="t('public.filters.remove', { name: label.text })"
          :data-test="`active-${label.id}`"
          @remove="removeFilter(label.id)"
          >{{ label.text }}</AChip
        >
        <AButton variant="ghost" size="sm" data-test="filter-clear" @click="clearFilters">{{
          t('public.filters.clear')
        }}</AButton>
      </div>
    </form>
    <!-- What a search found is told: with the fields closed the list is all that changes. -->
    <p class="a-visually-hidden" role="status">
      {{
        filtered && status === 'ready'
          ? t('public.filters.shown', { n: fmt.num(items.length) })
          : ''
      }}
    </p>

    <div v-if="status === 'loading'" class="auctions__grid" aria-busy="true" role="status">
      <span class="a-visually-hidden">{{ t('public.loading') }}</span>
      <ASkeleton v-for="n in 4" :key="n" shape="block" height="148px" />
    </div>

    <ABanner v-else-if="status === 'error'" tone="danger" data-test="auctions-error">
      {{ t('public.auctionsFailed') }} {{ failure }}
      <template #actions>
        <AButton variant="secondary" size="sm" @click="load">{{ t('common.retry') }}</AButton>
      </template>
    </ABanner>

    <ABanner v-else-if="nicknamesOff" tone="info" data-test="nicknames-off">
      {{ t('public.nicknamesOff') }}
    </ABanner>

    <AEmptyState
      v-else-if="items.length === 0"
      :title="filtered ? t('public.emptyFiltered') : t('public.empty')"
      :description="filtered ? undefined : t('public.emptyHint')"
      icon="clock"
      :heading-level="3"
      data-test="auctions-empty"
    />

    <template v-else>
      <ul class="auctions__grid" :aria-label="t('public.auctionsLabel')">
        <li v-for="item in items" :key="item.id" class="card" data-test="public-auction">
          <p class="card__meta">
            <span class="a-num card__date">{{ fmt.date(item.endedAt) }}</span>
            <span aria-hidden="true">·</span>
            <span class="a-num">{{ durationText(item.durationMs, t) }}</span>
            <span class="card__spacer" />
            <AChip :type="chipType(item.type)">{{
              auctionTypeLabel(item.type, item.typeLabel, t)
            }}</AChip>
          </p>
          <h3 class="card__name" data-testid="truncation-check">
            <RouterLink
              :to="{ name: 'public-auction', params: { handle, id: item.id } }"
              class="card__link"
              >{{ item.name }}</RouterLink
            >
          </h3>
          <div class="card__winner">
            <AIcon name="trophy" :size="16" class="card__trophy" />
            <p v-if="item.winner" class="card__winner-name" data-test="public-winner">
              <span class="a-visually-hidden">{{ t('public.winner') }}:</span>
              <span :class="{ card__hidden: item.winner.nameHidden }">{{ winnerName(item) }}</span>
            </p>
            <p v-else class="card__no-winner">{{ t('public.noWinner') }}</p>
          </div>
          <p class="card__facts">
            <span v-if="item.winner" class="card__method">{{
              methodText(item.winner.method, t)
            }}</span>
            <span
              v-if="item.winner?.chanceBp !== undefined"
              class="a-num"
              data-test="public-chance"
              >{{
                t('public.chance', { chance: fmt.pct(bpToPercent(item.winner.chanceBp)) })
              }}</span
            >
            <span class="a-num" :class="{ card__nobody: !item.participantCount }">{{
              t('public.tookPart', { n: fmt.num(item.participantCount) }, item.participantCount)
            }}</span>
            <span class="a-num">{{ fmt.count('lots', item.lotCount) }}</span>
          </p>
        </li>
      </ul>
      <ABanner v-if="moreFailure" tone="danger" compact>
        {{ t('public.moreFailed') }} {{ moreFailure }}
      </ABanner>
      <AButton
        v-if="cursor"
        variant="secondary"
        class="auctions__more"
        :loading="loadingMore"
        data-test="auctions-more"
        @click="loadMore"
        >{{ t('public.olderAuctions') }}</AButton
      >
    </template>
  </div>
</template>

<style scoped>
.auctions {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.auctions__filters {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.auctions__top {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.auctions__types {
  flex: 1 1 auto;
  min-width: 0;
}

.auctions__fields {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: var(--space-3);
}

/* The two dates, and one line under both about their days. */
.auctions__dates {
  display: grid;
  flex: 1 1 312px;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: var(--space-1) var(--space-3);
  max-width: 452px;
}

.auctions__utc {
  grid-column: 1 / -1;
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.auctions__nick {
  flex: 1 1 160px;
  min-width: 0;
}

/* Beside the field, not beside its label. */
.auctions__find {
  margin-top: calc(var(--font-size-md) * var(--line-height-body) + var(--space-1-5));
}

.auctions__active {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

/* One line: types, dates button, nickname. The dates open under it, and are named by a label
   while they are closed; the nickname is always in its field. */
@media (min-width: 900px) {
  .auctions,
  .auctions__filters {
    row-gap: var(--space-5);
  }

  .auctions__filters {
    flex-flow: row wrap;
    align-items: center;
  }

  .auctions__top,
  .auctions__fields {
    display: contents;
  }

  .auctions__types {
    flex: 0 1 auto;
  }

  .auctions__nick {
    position: relative;
    flex: 1 1 200px;
    max-width: 280px;
  }

  /* The placeholder says it; the label is for screen readers. */
  .auctions__nick :deep(.a-field__label) {
    position: absolute;
    opacity: 0;
  }

  /* In the gap under the field, so that nothing moves. */
  .auctions__nick :deep(.a-field__hint) {
    position: absolute;
    top: calc(100% + var(--space-1));
    line-height: var(--space-4);
    white-space: nowrap;
  }

  .auctions__find {
    margin-top: 0;
  }

  .auctions__dates,
  .auctions__active {
    flex: 1 1 100%;
    order: 1;
  }

  .auctions__narrow,
  .auctions__toggle :deep(svg),
  .card__nobody,
  .card__trophy:has(+ .card__no-winner),
  .auctions__fields:not(.auctions__fields--open) > .auctions__dates:not(:has([aria-invalid])),
  .auctions__fields--open ~ .auctions__active > .auctions__label--dates,
  .auctions__label--nickname,
  .auctions__find--dates {
    display: none;
  }
}

@media (min-width: 1100px) {
  .auctions__nick {
    margin-inline-start: auto;
  }
}

@media (min-width: 900px) and (hover: hover) {
  .auctions__toggle {
    height: var(--control-height-sm);
    font-size: var(--font-size-md);
  }

  .auctions__nick:not(:focus-within) :deep(.a-field__hint) {
    visibility: hidden;
  }
}

@media (max-width: 899px) {
  .auctions__wide,
  .auctions__fields:not(.auctions__fields--open),
  .auctions__active--type {
    display: none;
  }

  .auctions__fields {
    padding: var(--space-4);
    border-radius: var(--radius-lg);
    background: var(--color-surface);
    box-shadow: var(--shadow-1);
  }
}

@media (max-width: 480px) {
  .auctions__find--dates {
    flex: 1 1 100%;
    margin-top: 0;
  }
}

.auctions__grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 300px), 1fr));
  gap: var(--space-3-5);
  margin: 0;
  padding: 0;
  list-style: none;
}

.card {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: var(--space-2-5);
  min-width: 0;
  padding: var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.card:hover {
  box-shadow: var(--shadow-2);
}

.card:focus-within {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: var(--focus-ring-offset);
}

.card__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1-5);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.card__date {
  color: var(--color-text);
  font-weight: var(--font-weight-semibold);
}

.card__spacer {
  flex: 1 1 auto;
}

.card__name {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.card__link {
  color: var(--color-text);
  text-decoration: none;
}

.card__link:focus-visible {
  outline: none;
}

/* The whole card is clickable; the link stays the only focus stop. */
.card__link::after {
  content: '';
  position: absolute;
  inset: 0;
  border-radius: inherit;
}

.card__winner {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.card__trophy {
  flex: 0 0 auto;
  color: var(--color-accent-fg);
}

.card__winner-name {
  min-width: 0;
  overflow: hidden;
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-semibold);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.card__hidden,
.card__no-winner {
  color: var(--color-text-2);
}

.card__facts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1-5) var(--space-3);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.card__method {
  padding: var(--space-0-5) var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--color-accent-soft);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-semibold);
}

.auctions__more {
  align-self: center;
}
</style>
