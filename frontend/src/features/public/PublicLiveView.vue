<script setup lang="ts">
import { computed, onBeforeUnmount, ref, toRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import {
  ABanner,
  AButton,
  AChip,
  AConsoleLogo,
  AEmptyState,
  AIconButton,
  AProgress,
  ASkeleton,
  ATimer,
  formatDuration,
} from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import { auctionTypeLabel, chipType } from '@/features/auction/auctionTypes'
import { useLivePoll } from './useLivePoll'
import { bpToPercent } from './format'
import { usePageMeta } from './usePageMeta'
import PublicLayout from './components/PublicLayout.vue'
import PublicFailureState from './components/PublicFailureState.vue'
import LotLinks from './components/LotLinks.vue'
import { openReport } from './report'

/**
 * `/@handle/live` (M5-02, m5-design §3.3, §9.3): the running auction, read-only and polled.
 * Top 100 lots by amount with "+N more"; totals and chances only when the streamer shows them;
 * never per-person amounts, the queue or the wheel.
 */
const props = defineProps<{ handle: string }>()

const { t } = useI18n()
const fmt = useFormat()
const { data, failure, stale, serverOffsetMs, retry } = useLivePoll(toRef(props, 'handle'))

const live = computed(() => (data.value?.state === 'live' ? data.value : null))
const timer = computed(() => live.value?.timer)

/** Local clock, ticking only while the timer runs. */
const now = ref(Date.now())
let tick: ReturnType<typeof setInterval> | undefined
watch(
  () => timer.value?.state,
  (state) => {
    clearInterval(tick)
    tick = undefined
    if (state === 'running') tick = setInterval(() => (now.value = Date.now()), 250)
  },
  { immediate: true },
)
onBeforeUnmount(() => clearInterval(tick))

const remainingSeconds = computed(() => {
  const value = timer.value
  if (!value) return 0
  const ms =
    value.state === 'running' && value.endsAtMs !== undefined
      ? value.endsAtMs - (now.value + serverOffsetMs.value)
      : value.remainingMs
  return Math.max(0, Math.ceil(ms / 1000))
})

const timerLabel = computed(() =>
  timer.value?.state === 'running'
    ? t('public.live.timeLeft')
    : timer.value?.state === 'paused'
      ? t('public.live.paused')
      : t('public.live.stopped'),
)

function lotName(lot: { name: string; nameHidden?: boolean }): string {
  return lot.nameHidden ? t('public.nameHidden') : lot.name
}

usePageMeta({
  title: () =>
    live.value?.auction ? `${live.value.auction.name} · @${props.handle}` : `@${props.handle}`,
  noindex: () => failure.value !== null && failure.value !== 'other',
})
</script>

<template>
  <PublicLayout :handle="handle" :report-target="{ kind: 'live' }">
    <section v-if="!data && !failure" class="board" aria-busy="true" role="status">
      <span class="a-visually-hidden">{{ t('public.loading') }}</span>
      <ASkeleton shape="text" width="40%" height="32px" />
      <ASkeleton v-for="n in 4" :key="n" shape="block" height="52px" />
    </section>

    <PublicFailureState
      v-else-if="failure && failure !== 'other'"
      :failure="failure"
      @retry="retry"
    />
    <PublicFailureState v-else-if="failure === 'other' && !data" failure="other" @retry="retry" />

    <section v-else-if="!live" class="board" data-test="live-none">
      <AEmptyState
        :title="t('public.live.noneTitle')"
        :description="t('public.live.noneBody')"
        icon="tv"
        :heading-level="1"
      >
        <RouterLink :to="{ name: 'public-history', params: { handle } }" class="board__history">{{
          t('public.live.toHistory')
        }}</RouterLink>
      </AEmptyState>
    </section>

    <template v-else>
      <ABanner v-if="stale" tone="warning" compact data-test="live-stale">
        {{ t('public.live.stale') }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="retry">{{ t('common.retry') }}</AButton>
        </template>
      </ABanner>

      <section class="head" aria-labelledby="live-name">
        <div class="head__text">
          <p class="head__badge">
            <span class="head__dot" aria-hidden="true" />{{ t('public.live.badge') }}
          </p>
          <h1
            id="live-name"
            class="head__name"
            data-testid="truncation-check"
            data-test="live-name"
          >
            {{ live.auction?.name }}
          </h1>
          <AChip v-if="live.auction" :type="chipType(live.auction.type)">{{
            auctionTypeLabel(live.auction.type, live.auction.typeLabel, t)
          }}</AChip>
        </div>
        <div v-if="timer" class="head__timer" data-test="live-timer">
          <ATimer
            :seconds="remainingSeconds"
            size="md"
            :paused="timer.state !== 'running'"
            :urgent="timer.state === 'running' && remainingSeconds <= 10"
            :label="`${timerLabel}: ${formatDuration(remainingSeconds)}`"
          />
          <p class="head__timer-label">{{ timerLabel }}</p>
        </div>
      </section>

      <section class="board" aria-labelledby="live-lots">
        <h2 id="live-lots" class="board__title">{{ t('public.live.lots') }}</h2>
        <p v-if="live.totalsHidden" class="board__note">{{ t('public.live.totalsHidden') }}</p>
        <AEmptyState
          v-if="live.lots.length === 0"
          :title="t('public.live.noLots')"
          icon="gavel"
          :heading-level="3"
          compact
        />
        <ol v-else class="board__list" data-test="live-lots">
          <li v-for="(lot, index) in live.lots" :key="lot.number" class="lot" data-test="live-lot">
            <span class="lot__rank a-num">{{ index + 1 }}</span>
            <div class="lot__main">
              <p class="lot__title" data-testid="truncation-check">
                <span class="a-lot-number lot__number">#{{ lot.number }}</span>
                <span class="lot__name" :class="{ 'lot__name--hidden': lot.nameHidden }">{{
                  lotName(lot)
                }}</span>
                <AConsoleLogo
                  v-if="lot.exclusive"
                  :console="lot.exclusive"
                  :label="t(`lots.exclusive.${lot.exclusive}`)"
                />
                <LotLinks class="lot__links" :links="lot.links" :name="lot.name" />
              </p>
              <AProgress
                v-if="lot.chanceBp !== undefined"
                :value="bpToPercent(lot.chanceBp)"
                :max="100"
                :label="t('public.chance', { chance: fmt.pct(bpToPercent(lot.chanceBp)) })"
              />
              <p v-if="lot.contributors?.length" class="lot__people">
                {{ lot.contributors.join(', ') }}
              </p>
            </div>
            <div class="lot__figures a-num">
              <span
                v-if="!live.totalsHidden && lot.total !== undefined"
                class="lot__total"
                data-testid="truncation-check"
                data-test="live-total"
                >{{ t('public.points', { n: fmt.num(lot.total) }) }}</span
              >
              <span v-if="lot.chanceBp !== undefined" class="lot__chance" data-test="live-chance">{{
                `${fmt.pct(bpToPercent(lot.chanceBp))}%`
              }}</span>
            </div>
            <AIconButton
              icon="flag"
              variant="ghost"
              size="sm"
              class="lot__report"
              :label="t('report.lot', { name: lotName(lot) })"
              data-test="live-lot-report"
              @click="
                openReport(handle, {
                  kind: 'lot',
                  auctionId: live.auction?.id,
                  lotNumber: lot.number,
                  text: lot.nameHidden ? undefined : lot.name,
                  nicknames: lot.contributors ?? [],
                })
              "
            />
          </li>
        </ol>
        <p v-if="live.moreLots > 0" class="board__more a-num" data-test="live-more">
          {{ t('public.live.more', { n: fmt.num(live.moreLots) }, live.moreLots) }}
        </p>
      </section>
    </template>
  </PublicLayout>
</template>

<style scoped>
.head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  padding: var(--space-6);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.head__text {
  display: flex;
  flex: 1 1 260px;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--space-2);
  min-width: 0;
}

.head__badge {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1-5);
  color: var(--color-danger);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
}

.head__dot {
  width: 8px;
  height: 8px;
  border-radius: var(--radius-pill);
  background: currentColor;
}

.head__name {
  font-family: var(--font-display);
  font-size: var(--font-size-8xl);
  font-weight: var(--font-weight-semibold);
  line-height: 1.1;
  overflow-wrap: anywhere;
}

.head__timer {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-1);
}

.head__timer-label {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.board {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.board__title {
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

.board__note,
.board__more {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.board__history {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-md);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-semibold);
}

.board__list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.lot {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.lot__rank {
  flex: 0 0 var(--space-6);
  color: var(--color-text-2);
  font-weight: var(--font-weight-semibold);
}

.lot__main {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: var(--space-1-5);
  min-width: 0;
}

/* Running text: the links follow the last word instead of taking a row of their own. */
.lot__title {
  overflow-wrap: anywhere;
}

.lot__title > * {
  margin-inline-end: var(--space-2);
}

.lot__number {
  color: var(--color-text-2);
}

.lot__name {
  font-weight: var(--font-weight-semibold);
}

/* Full-size targets that do not push the lines of the name apart. */
.lot__links {
  margin-block: calc(var(--space-3) * -1);
  vertical-align: middle;
}

.lot__name--hidden {
  color: var(--color-text-2);
  font-weight: var(--font-weight-regular);
}

.lot__people {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  overflow-wrap: anywhere;
}

.lot__figures {
  display: flex;
  flex: 0 0 auto;
  flex-direction: column;
  align-items: flex-end;
  gap: var(--space-0-5);
}

.lot__total {
  font-weight: var(--font-weight-semibold);
}

.lot__chance {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

@media (max-width: 480px) {
  /* The figures go under the name: beside it they leave the name too little room. */
  .lot {
    display: grid;
    grid-template-columns: var(--space-5) minmax(0, 1fr) auto;
    gap: var(--space-1) var(--space-2);
  }

  .lot__rank,
  .lot__report {
    grid-row: 1 / span 2;
  }

  .lot__report {
    grid-column: 3;
    margin-inline-end: calc(var(--space-3) * -1);
  }

  .lot__figures {
    flex-direction: row;
    gap: var(--space-3);
  }

  .head {
    padding: var(--space-4);
  }

  .head__name {
    font-size: var(--font-size-6xl);
  }

  .board {
    padding: var(--space-3) var(--space-4);
  }
}
</style>
