<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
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

/** M5-01: the streamer's ended auctions, newest first, with type, date and nickname filters. */
const props = defineProps<{ handle: string; showNicknames: boolean }>()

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

function searchNickname() {
  nickname.value = nicknameText.value.trim().slice(0, MaxNicknameLength)
}

function clearFilters() {
  type.value = ''
  from.value = ''
  to.value = ''
  nicknameText.value = ''
  nickname.value = ''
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
      @submit.prevent="searchNickname"
    >
      <TypeFilter v-model="type" :label="t('public.filters.type')" />
      <div class="auctions__row">
        <div class="auctions__date">
          <AInput
            v-model="from"
            type="date"
            size="sm"
            :label="t('public.filters.from')"
            :hint="t('public.filters.utc')"
            data-test="filter-from"
          />
        </div>
        <div class="auctions__date">
          <AInput
            v-model="to"
            type="date"
            size="sm"
            :label="t('public.filters.to')"
            :hint="t('public.filters.utc')"
            :error="rangeError || undefined"
            data-test="filter-to"
          />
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
          <AButton type="submit" variant="secondary" size="sm" data-test="filter-find">{{
            t('public.filters.find')
          }}</AButton>
        </div>
      </div>
      <AButton
        v-if="filtered"
        variant="ghost"
        size="sm"
        class="auctions__clear"
        data-test="filter-clear"
        @click="clearFilters"
        >{{ t('public.filters.clear') }}</AButton
      >
    </form>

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
            <span class="a-num">{{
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

.auctions__row {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: var(--space-3);
}

.auctions__date {
  flex: 1 1 150px;
  max-width: 220px;
}

.auctions__nick {
  display: flex;
  flex: 2 1 260px;
  align-items: flex-end;
  gap: var(--space-2);
}

.auctions__nick > :first-child {
  flex: 1 1 auto;
  min-width: 0;
}

/* The button sits next to the input, not next to its hint. */
.auctions__nick > :last-child {
  margin-bottom: calc(var(--font-size-sm) * 1.4 + var(--space-1));
}

.auctions__clear {
  align-self: flex-start;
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
  font-style: italic;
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
