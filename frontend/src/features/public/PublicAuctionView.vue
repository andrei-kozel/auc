<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { AChip, AConsoleLogo, AIcon, AIconButton, ASkeleton } from '@/shared/ui'
import type { PublicAuctionDetail, PublicHistoryLot } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useFormat } from '@/shared/i18n/format'
import { auctionTypeLabel, chipType, lotTypeLabel } from '@/features/auction/auctionTypes'
import { publicApi } from './api'
import { publicFailure, type PublicFailure } from './errors'
import { bpToPercent, durationText, methodText } from './format'
import { usePageMeta } from './usePageMeta'
import PublicLayout from './components/PublicLayout.vue'
import PublicFailureState from './components/PublicFailureState.vue'
import LotLinks from './components/LotLinks.vue'
import { openReport, type ReportTarget } from './report'

/**
 * `/@handle/auctions/:id` (M5-01): one ended auction — the winner, and every lot by final place
 * with its links, bidder count and (when the streamer shows them) totals, chances and nicknames.
 */
const props = defineProps<{ handle: string; id: string }>()

const { t } = useI18n()
const fmt = useFormat()

const detail = shallowRef<PublicAuctionDetail | null>(null)
const status = ref<'loading' | 'ready' | 'error'>('loading')
const failure = ref<PublicFailure>('other')
const failureDetail = ref('')

let request: AbortController | undefined

async function load() {
  request?.abort()
  const mine = new AbortController()
  request = mine
  status.value = 'loading'
  try {
    const result = await publicApi.auction(props.handle, props.id, mine.signal)
    if (request !== mine) return
    detail.value = result
    status.value = 'ready'
  } catch (error) {
    if (request !== mine || mine.signal.aborted) return
    failure.value = publicFailure(error)
    failureDetail.value = apiErrorMessage(error, t)
    status.value = 'error'
  }
}

watch(
  () => [props.handle, props.id] as const,
  () => void load(),
  { immediate: true },
)
onBeforeUnmount(() => request?.abort())

const winnerLot = computed(() => detail.value?.lots.find((lot) => lot.won))

function lotName(lot: { name: string; nameHidden?: boolean }): string {
  return lot.nameHidden ? t('public.nameHidden') : lot.name
}

function hasTotal(lot: PublicHistoryLot): boolean {
  return !detail.value?.totalsHidden && lot.total !== undefined
}

const pageTarget = computed<ReportTarget>(() => ({
  kind: 'auction',
  auctionId: props.id,
  text: detail.value?.name,
}))

function reportLot(lot: PublicHistoryLot) {
  openReport(props.handle, {
    kind: 'lot',
    auctionId: props.id,
    lotNumber: lot.number,
    text: lot.nameHidden ? undefined : lot.name,
    nicknames: detail.value?.nicknamesHidden ? [] : (lot.contributors ?? []),
  })
}

usePageMeta({
  title: () => (detail.value ? `${detail.value.name} · @${props.handle}` : `@${props.handle}`),
  noindex: () => status.value === 'error' && failure.value !== 'other',
})
</script>

<template>
  <PublicLayout :handle="handle" :report-target="pageTarget">
    <RouterLink :to="{ name: 'public-history', params: { handle } }" class="back">
      <AIcon name="chevron-left" :size="16" />
      {{ t('public.allAuctions') }}
    </RouterLink>

    <section v-if="status === 'loading'" class="head" aria-busy="true" role="status">
      <span class="a-visually-hidden">{{ t('public.loading') }}</span>
      <ASkeleton shape="text" width="50%" height="32px" />
      <ASkeleton v-for="n in 4" :key="n" shape="block" height="52px" />
    </section>

    <PublicFailureState
      v-else-if="status === 'error'"
      :failure="failure"
      :detail="failureDetail"
      :handle="handle"
      @retry="load"
    />

    <template v-else-if="detail">
      <div class="top">
        <section class="head" aria-labelledby="auction-name">
          <h1
            id="auction-name"
            class="head__name"
            data-testid="truncation-check"
            data-test="auction-name"
          >
            {{ detail.name }}
          </h1>
          <ul class="head__facts" :aria-label="t('public.detail.facts')">
            <li class="fact a-num">
              <AIcon name="calendar" :size="14" />{{ fmt.date(detail.endedAt) }}
            </li>
            <li class="fact a-num">
              <AIcon name="clock" :size="14" />{{ durationText(detail.durationMs, t) }}
            </li>
            <li class="fact fact--chip">
              <AChip :type="chipType(detail.type)">{{
                auctionTypeLabel(detail.type, detail.typeLabel, t)
              }}</AChip>
            </li>
            <li class="fact a-num">
              <AIcon name="users" :size="14" />{{
                t(
                  'public.tookPart',
                  { n: fmt.num(detail.participantCount) },
                  detail.participantCount,
                )
              }}
              · {{ fmt.count('lots', detail.lotCount) }}
            </li>
          </ul>
        </section>

        <section class="winner" :aria-label="t('public.winner')" data-test="detail-winner">
          <AIcon name="trophy" :size="24" />
          <div class="winner__text">
            <p class="winner__label">{{ t('public.winner') }}</p>
            <template v-if="detail.winner">
              <p
                class="winner__name"
                data-testid="truncation-check"
                :class="{ 'winner__name--hidden': detail.winner.nameHidden }"
              >
                {{ lotName(detail.winner) }}
              </p>
              <p class="winner__meta">
                {{ methodText(detail.winner.method, t) }}
                <template v-if="detail.winner.chanceBp !== undefined">
                  ·
                  <span class="a-num" data-test="detail-chance">{{
                    t('public.chance', { chance: fmt.pct(bpToPercent(detail.winner.chanceBp)) })
                  }}</span>
                </template>
                <template v-if="winnerLot">
                  ·
                  <span class="a-num">{{
                    t('public.detail.backers', { n: winnerLot.bidderCount }, winnerLot.bidderCount)
                  }}</span>
                </template>
              </p>
            </template>
            <p v-else class="winner__name winner__name--hidden">{{ t('public.noWinner') }}</p>
          </div>
        </section>
      </div>

      <section class="lots" aria-labelledby="lots-title">
        <h2 id="lots-title" class="lots__title">{{ t('public.detail.lots') }}</h2>
        <p v-if="detail.totalsHidden || detail.nicknamesHidden" class="lots__note">
          {{
            detail.totalsHidden && detail.nicknamesHidden
              ? t('public.detail.hiddenBoth')
              : detail.totalsHidden
                ? t('public.detail.hiddenTotals')
                : t('public.detail.hiddenNicknames')
          }}
        </p>
        <ol class="lots__list" :aria-label="t('public.detail.byPlace')">
          <li
            v-for="lot in detail.lots"
            :key="lot.number"
            class="lot"
            :class="{ 'lot--won': lot.won }"
            data-test="detail-lot"
          >
            <span
              class="lot__place a-num"
              :class="{ 'lot__place--top': lot.place <= 3 }"
              :aria-label="t('public.detail.place', { n: lot.place })"
              >{{ lot.place }}</span
            >
            <div class="lot__main">
              <p class="lot__title">
                <span class="lot__number a-lot-number">#{{ lot.number }}</span>
                <span
                  class="lot__name"
                  data-testid="truncation-check"
                  :class="{ 'lot__name--hidden': lot.nameHidden }"
                  >{{ lotName(lot) }}</span
                >
                <AConsoleLogo
                  v-if="lot.exclusive"
                  :console="lot.exclusive"
                  :label="t(`lots.exclusive.${lot.exclusive}`)"
                />
                <span v-if="lot.won" class="lot__won">{{ t('public.detail.won') }}</span>
                <LotLinks :links="lot.links" :name="lot.name" />
                <AIconButton
                  icon="flag"
                  variant="ghost"
                  size="sm"
                  class="lot__report"
                  :label="t('report.lot', { name: lotName(lot) })"
                  data-test="lot-report"
                  @click="reportLot(lot)"
                />
              </p>
              <p class="lot__facts">
                <AChip v-if="lot.type" :type="chipType(lot.type)" data-test="lot-type">{{
                  lotTypeLabel(lot.type, detail, t)
                }}</AChip>
                <span class="a-num">{{
                  t('public.detail.bidders', { n: fmt.num(lot.bidderCount) }, lot.bidderCount)
                }}</span>
                <span v-if="hasTotal(lot)" class="a-num" data-test="lot-total">{{
                  t('public.points', { n: fmt.num(lot.total ?? 0) })
                }}</span>
                <span v-if="lot.chanceBp !== undefined" class="a-num" data-test="lot-chance">{{
                  t('public.chance', { chance: fmt.pct(bpToPercent(lot.chanceBp)) })
                }}</span>
              </p>
              <ul
                v-if="!detail.nicknamesHidden && lot.contributors?.length"
                class="lot__people"
                :aria-label="t('public.detail.whoBid')"
                data-test="lot-contributors"
              >
                <li v-for="(name, i) in lot.contributors" :key="i" class="lot__person">
                  {{ name }}
                </li>
                <li
                  v-if="lot.bidderCount > lot.contributors.length"
                  class="lot__person lot__person--more a-num"
                >
                  {{ t('public.detail.more', { n: lot.bidderCount - lot.contributors.length }) }}
                </li>
              </ul>
            </div>
          </li>
        </ol>
      </section>
    </template>
  </PublicLayout>
</template>

<style scoped>
.back {
  display: inline-flex;
  align-self: flex-start;
  align-items: center;
  gap: var(--space-1-5);
  min-height: var(--control-height-md);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-semibold);
  text-decoration: none;
}

.top {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-5);
}

.head {
  display: flex;
  flex: 999 1 420px;
  flex-direction: column;
  gap: var(--space-2-5);
  min-width: 0;
  padding: var(--space-6);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.head__name {
  font-family: var(--font-display);
  font-size: var(--font-size-8xl);
  font-weight: var(--font-weight-semibold);
  line-height: 1.1;
  overflow-wrap: anywhere;
}

.head__facts {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.fact {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1-5);
  min-height: 30px;
  padding: 0 var(--space-3);
  border-radius: var(--radius-pill);
  background: var(--color-surface-2);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
}

.fact--chip {
  min-width: 0;
  padding: 0;
  background: none;
}

.winner {
  display: flex;
  flex: 1 1 300px;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
  padding: var(--space-6);
  border-radius: var(--radius-xl);
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.winner__text {
  min-width: 0;
}

.winner__label {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
}

.winner__name {
  font-family: var(--font-display);
  font-size: var(--font-size-6xl);
  font-weight: var(--font-weight-semibold);
  line-height: 1.1;
  overflow-wrap: anywhere;
}

.winner__name--hidden {
  font-style: italic;
}

.winner__meta {
  margin-top: var(--space-1);
  font-size: var(--font-size-md);
}

.lots {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.lots__title {
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

.lots__note {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.lots__list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.lot {
  display: flex;
  gap: var(--space-3);
  padding: var(--space-3) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.lot__place {
  display: flex;
  flex: 0 0 34px;
  align-items: center;
  justify-content: center;
  height: 34px;
  border-radius: var(--radius-pill);
  background: var(--color-surface-2);
  color: var(--color-text-2);
  font-weight: var(--font-weight-semibold);
}

.lot__place--top {
  background: var(--color-accent-soft);
  color: var(--color-accent-fg);
}

.lot--won .lot__place {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.lot__main {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: var(--space-1-5);
  min-width: 0;
}

.lot__title {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-2);
  min-height: var(--control-height-sm);
}

.lot__number {
  color: var(--color-text-2);
}

.lot__name {
  min-width: 0;
  font-weight: var(--font-weight-semibold);
  overflow-wrap: anywhere;
}

.lot__name--hidden {
  color: var(--color-text-2);
  font-style: italic;
  font-weight: var(--font-weight-regular);
}

.lot__won {
  padding: var(--space-0-5) var(--space-2);
  border-radius: var(--radius-pill);
  background: var(--color-accent-soft);
  color: var(--color-accent-fg);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
}

.lot__facts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-3);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.lot__people {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1-5);
  margin: 0;
  padding: 0;
  list-style: none;
}

.lot__person {
  max-width: 100%;
  padding: var(--space-0-5) var(--space-2-5);
  border-radius: var(--radius-pill);
  background: var(--color-surface-2);
  font-size: var(--font-size-sm);
  overflow-wrap: anywhere;
}

.lot__person--more {
  background: none;
  color: var(--color-text-2);
  font-weight: var(--font-weight-semibold);
}

@media (max-width: 480px) {
  .head,
  .winner {
    padding: var(--space-4);
  }

  .head__name {
    font-size: var(--font-size-6xl);
  }

  .lots {
    padding: var(--space-3) var(--space-4);
  }
}
</style>
