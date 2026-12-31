<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import {
  ABackLink,
  ABanner,
  AButton,
  AChip,
  AConsoleLogo,
  AEmptyState,
  APageTitle,
  ASkeleton,
  ATable,
  ATd,
  ATh,
  ATr,
  useToast,
} from '@/shared/ui'
import { api, isApiError } from '@/shared/api/http'
import { CodeAuctionNotFound, type AuctionState, type Lot } from '@/shared/api/contract'
import { CodeNotFound } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import AppShell from '@/features/shell/AppShell.vue'
import { useSettingsStore } from '@/features/settings/store'
import SettingsFailedNotice from '@/features/settings/components/SettingsFailedNotice.vue'
import { auctionTypeLabel, chipType, lotTypeLabel } from '@/features/auction/auctionTypes'
import { isStreamer } from '@/features/auction/capabilities'
import { chanceOf, sumEffective, tableOf, visibleLots } from '@/features/auction/derive'
import { downloadText, lotsFileName, toLotsFile } from '@/features/auction/lotsFile'
import { methodText } from '@/shared/lib/winnerMethod'
import { winnerChances } from './winnerFacts'
import PublicNicknames from './PublicNicknames.vue'
import { useAuthStore } from '@/features/auth/store'
import { getRealtimeClient, onRealtimeOpen, onRedemptions } from '@/shared/api/ws'
import { createReloader } from '@/shared/lib/reloader'
import { redemptionsApi } from '@/features/redemptions/api'
import { useSettleStore } from '@/features/redemptions/settle'

/** /history/:id — the final, read-only table of one auction (M1-08). */
const props = defineProps<{ id: string }>()

const { t } = useI18n()
const fmt = useFormat()
const router = useRouter()
const settingsStore = useSettingsStore()
/**
 * Hide amounts covers history too (product owner): amounts and chances are masked while the
 * setting is on, and until the settings are known, so a blind auction never flashes its numbers.
 */
const hideAmounts = computed(() => settingsStore.effectiveHideAmounts)

void settingsStore.ensureLoaded().catch(() => {})

const state = shallowRef<AuctionState | null>(null)
const status = ref<'loading' | 'ready' | 'error'>('loading')
const failure = ref('')
/** The error may go away by itself (network, server busy): offer Retry. */
const retryable = ref(false)
/** There is no such auction: a page of its own says so, not an error (PG-15). */
const missing = ref(false)

/** Largest first, ranked; with Hide amounts by number and unranked, as order is a standing (H8). */
const lots = computed<Lot[]>(() =>
  state.value
    ? visibleLots(state.value.lots, {
        pinning: false,
        lotSort: hideAmounts.value ? 'number' : 'amount',
      })
    : [],
)
const sum = computed(() => sumEffective(lots.value))
const meta = computed(() => state.value?.auction)
const winner = computed(() => meta.value?.winner)
const chances = computed(() => winnerChances(winner.value))
/** Original bids, as in the history list and the dashboard: a split bid counts once (PD5-11). */
const bidCount = computed(
  () =>
    new Set(state.value?.lots.flatMap((lot) => lot.bids.map((b) => b.splitGroupId ?? b.id))).size,
)
const total = computed(() => lots.value.reduce((s, lot) => s + lot.total, 0))
/** M5-04: the streamer's handle for "View on public page" (ended auctions only). */
const auth = useAuthStore()
const handle = computed(() => auth.me?.streamer?.handle ?? '')

let request: AbortController | undefined

async function load(id: string) {
  // Only the latest request may answer: /history/a1 → /history/a2 must never show a1 under a2.
  request?.abort()
  const mine = new AbortController()
  request = mine
  status.value = 'loading'
  try {
    const result = await api.get<AuctionState>(`/api/v1/auctions/${encodeURIComponent(id)}`, {
      signal: mine.signal,
    })
    if (request !== mine) return
    state.value = result
    status.value = 'ready'
  } catch (error) {
    if (request !== mine || mine.signal.aborted) return
    const notFound = isApiError(error, CodeAuctionNotFound) || isApiError(error, CodeNotFound)
    const forbidden = isApiError(error) && error.status === 403
    missing.value = notFound
    failure.value = forbidden
      ? t('board.forbidden')
      : `${t('history.resultLoadFailed')} ${apiErrorMessage(error, t)}`
    retryable.value = !notFound && !forbidden
    status.value = 'error'
  }
}

watch(
  () => props.id,
  (id) => void load(id),
  { immediate: true },
)

// ── open channel-point redemptions of this auction (M3-05: "N unsettled → Settle") ──
const unsettled = ref(0)
const settle = useSettleStore()
const toast = useToast()

/** Ended auctions only; one request in flight, throttled for message bursts (review M4, L1). */
const unsettledLoader = createReloader(
  async () => {
    const id = props.id
    if (meta.value?.status !== 'ended' || meta.value.id !== id) return { id, count: 0 }
    try {
      return { id, count: (await redemptionsApi.preview(id)).count }
    } catch {
      // Unknown (offline, no Twitch history): show nothing rather than a guess.
      return { id, count: 0 }
    }
  },
  ({ id, count }) => {
    if (props.id === id) unsettled.value = count
  },
)

watch(
  () => [meta.value?.id, meta.value?.status],
  () => void unsettledLoader.load().catch(() => {}),
)

// Another auction: its count is unknown until its own preview answers (M3 review M21).
watch(
  () => props.id,
  () => {
    unsettledLoader.cancel()
    unsettled.value = 0
  },
)

// The settle dialog closed (settled, or dismissed): the count may have changed.
watch(
  () => settle.open,
  (open, was) => {
    if (was && !open) void unsettledLoader.load().catch(() => {})
  },
)

async function openSettle() {
  const id = props.id
  const anything = await settle.show({ auctionId: id })
  // Moved on to another auction meanwhile: this answer is not about it.
  if (props.id !== id) return
  if (!anything) {
    unsettled.value = 0
    toast.show({ message: t('settleRedemptions.nothingLeft'), tone: 'success' })
  }
}

/** `redemptions` messages arrive over the socket: hold it while this page is open. */
let stopRedemptions: (() => void) | undefined
let stopOpen: (() => void) | undefined
let releaseSocket: (() => void) | undefined
onMounted(() => {
  releaseSocket = getRealtimeClient().hold()
  stopRedemptions = onRedemptions(() => unsettledLoader.schedule())
  // Messages missed while the socket was down (M3 review L24).
  stopOpen = onRealtimeOpen(() => unsettledLoader.schedule())
})

onBeforeUnmount(() => {
  stopRedemptions?.()
  stopOpen?.()
  releaseSocket?.()
  unsettledLoader.dispose()
  request?.abort()
  request = undefined
})

function exportLots() {
  const auction = meta.value
  if (!auction || !state.value) return
  const file = toLotsFile({
    name: auction.name,
    auctionType: auction.type,
    typeLabel: auction.typeLabel,
    lots: tableOf(state.value.lots),
  })
  downloadText(lotsFileName(auction.name), JSON.stringify(file, null, 2))
}

/** On their own auction the viewer's settings also name the types it had before. */
function lotType(lot: Lot): string {
  const own = isStreamer(state.value?.viewer)
  return lotTypeLabel(lot.type, meta.value, t, own ? settingsStore.settings.auctionTypes : [])
}

function chanceText(lot: Lot): string {
  if (hideAmounts.value) return maskedAmount
  const chance = chanceOf(lot, sum.value)
  return chance === null ? '—' : `${fmt.pct(chance)}%`
}
</script>

<template>
  <AppShell>
    <div class="result">
      <ABackLink to="/history" :label="t('history.back')" data-test="result-back" />

      <SettingsFailedNotice />

      <section
        v-if="status === 'loading'"
        aria-busy="true"
        :aria-label="t('history.loading')"
        class="result__card"
      >
        <ASkeleton shape="text" width="40%" height="28px" />
        <ASkeleton v-for="n in 5" :key="n" shape="block" height="40px" />
      </section>

      <AEmptyState
        v-else-if="status === 'error' && missing"
        icon="search"
        :title="t('history.notFound')"
        :description="t('history.notFoundBody')"
        :heading-level="1"
        data-test="result-not-found"
      />
      <ABanner v-else-if="status === 'error'" tone="danger" data-test="result-error"
        >{{ failure }}
        <template v-if="retryable" #actions>
          <AButton variant="secondary" size="sm" data-test="result-retry" @click="load(id)">{{
            t('common.retry')
          }}</AButton>
        </template>
      </ABanner>

      <template v-else-if="state && meta">
        <header class="result__header">
          <APageTitle data-test="result-name">{{ meta.name }}</APageTitle>
          <p class="result__meta">
            <AChip :type="chipType(meta.type)">{{
              auctionTypeLabel(meta.type, meta.typeLabel, t)
            }}</AChip>
            <span class="a-num">{{
              t('history.created', { date: fmt.dateTime(meta.createdAt) })
            }}</span>
            <span v-if="meta.endedAt" class="a-num">{{
              t('history.endedAt', { date: fmt.dateTime(meta.endedAt) })
            }}</span>
          </p>
          <p class="result__meta a-num">
            {{
              t('history.counts', {
                lots: fmt.count('lots', lots.length),
                bids: fmt.count('bids', bidCount),
                total: fmt.amount(total, hideAmounts),
              })
            }}
          </p>
          <a
            v-if="meta.status === 'ended' && handle"
            :href="`/@${handle}/auctions/${meta.id}`"
            target="_blank"
            rel="noopener"
            class="result__public"
            data-test="result-public-link"
            >{{ t('history.viewPublic') }}</a
          >
        </header>

        <ABanner v-if="meta.status !== 'ended'" tone="info">
          {{ t('history.stillLive') }}
          <template #actions>
            <AButton variant="secondary" size="sm" @click="router.push('/')">{{
              t('history.openBoard')
            }}</AButton>
          </template>
        </ABanner>
        <ABanner
          v-else
          :tone="winner?.lotName ? 'success' : 'info'"
          :icon="winner?.lotName ? 'trophy' : 'flag'"
          data-test="result-winner"
        >
          {{
            winner?.lotName
              ? hideAmounts
                ? t('history.winnerHidden', { name: winner.lotName })
                : t('history.winner', { name: winner.lotName, amount: fmt.num(winner.total) })
              : t('history.noWinner')
          }}
          <template v-if="winner?.lotName" #meta>
            <span data-test="result-method">{{ methodText(winner.method, t) }}</span>
            <!-- Chances reveal the standings: hidden with the amounts. -->
            <template v-if="!hideAmounts && chances">
              ·
              <span class="a-num" data-test="result-chance">{{
                t('history.chance', { chance: fmt.pct(chances.chance) })
              }}</span>
              ·
              <span class="a-num" data-test="result-at-or-below">{{
                t('history.atOrBelow', { chance: fmt.pct(chances.atOrBelow) })
              }}</span>
            </template>
            <template v-else-if="!hideAmounts"> · {{ t('history.chanceUnknown') }}</template>
          </template>
        </ABanner>

        <ABanner v-if="unsettled > 0" tone="warning" icon="coins" data-test="result-unsettled">
          <span class="a-num">{{
            t('settleRedemptions.historyBanner', { n: fmt.num(unsettled) }, unsettled)
          }}</span>
          <template #actions>
            <AButton variant="secondary" size="sm" data-test="result-settle" @click="openSettle">{{
              t('settleRedemptions.historySettle')
            }}</AButton>
          </template>
        </ABanner>

        <section class="result__card" aria-labelledby="result-lots">
          <div class="result__head">
            <h2 id="result-lots" class="result__h2">{{ t('history.lotsTitle') }}</h2>
            <AButton
              variant="secondary"
              size="sm"
              icon-start="external-link"
              :disabled="lots.length === 0"
              data-test="result-export"
              @click="exportLots"
            >
              {{ t('history.export') }}
            </AButton>
          </div>
          <ATable
            :caption="t('history.tableCaption', { name: meta.name })"
            hide-caption
            min-width="var(--result-table-min)"
          >
            <thead>
              <tr>
                <ATh v-if="!hideAmounts" width="64px">{{ t('history.colRank') }}</ATh>
                <ATh class="result__wide" width="56px">{{ t('lots.colNumber') }}</ATh>
                <ATh>{{ t('lots.colLot') }}</ATh>
                <ATh class="result__wide" width="110px">{{ t('lots.colType') }}</ATh>
                <ATh class="result__wide" align="end" width="110px">{{ t('lots.colTotal') }}</ATh>
                <ATh class="result__wide" align="end" width="100px">{{
                  t('history.colChance')
                }}</ATh>
              </tr>
            </thead>
            <tbody>
              <ATr
                v-for="(lot, index) in lots"
                :key="lot.id"
                :highlighted="winner?.lotId === lot.id"
                data-test="result-lot"
              >
                <ATd v-if="!hideAmounts" muted numeric class="result__rank" data-test="result-rank"
                  ><span class="result__place">{{ index + 1 }}</span></ATd
                >
                <ATd muted numeric class="a-lot-number result__wide">#{{ lot.number }}</ATd>
                <ATd class="result__lot">
                  <span class="result__name">
                    <span class="result__number a-lot-number">#{{ lot.number }}</span>
                    {{ lot.name }}
                    <AConsoleLogo
                      v-if="lot.exclusive"
                      class="result__console"
                      :console="lot.exclusive"
                      :label="t(`lots.exclusive.${lot.exclusive}`)"
                    />
                    <span v-if="winner?.lotId === lot.id" class="result__won">{{
                      t('public.detail.won')
                    }}</span>
                  </span>
                  <!-- Phones: these columns are gone, their values stand under the name. -->
                  <span class="result__under a-num" data-test="result-under">
                    <strong :class="{ 'a-hidden-amount': hideAmounts }">{{
                      t('public.points', { n: fmt.amount(lot.total, hideAmounts) })
                    }}</strong>
                    <span>{{ chanceText(lot) }}</span>
                  </span>
                </ATd>
                <ATd class="result__type result__wide"
                  ><AChip :type="chipType(lot.type)" :title="lotType(lot)">{{
                    lotType(lot)
                  }}</AChip></ATd
                >
                <ATd numeric class="result__wide"
                  ><span :class="{ 'a-hidden-amount': hideAmounts }" data-test="result-total">{{
                    fmt.amount(lot.total, hideAmounts)
                  }}</span></ATd
                >
                <ATd numeric class="result__wide" data-test="result-chance-cell">{{
                  chanceText(lot)
                }}</ATd>
              </ATr>
            </tbody>
          </ATable>
        </section>

        <PublicNicknames v-if="meta.status === 'ended'" :lots="state.lots" />
      </template>
    </div>
  </AppShell>
</template>

<style scoped>
.result {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  max-width: 960px;
}

.result__card {
  --result-table-min: 640px;
}

.result__under,
.result__number,
.result__won {
  display: none;
}

@media (max-width: 767px) {
  .result__card {
    --result-table-min: 0;
  }

  .result__wide {
    display: none;
  }

  /* A list like the one on the public page: place, name, points. No columns to name. */
  .result__card thead {
    display: none;
  }

  .result__card tr,
  .result__card tr:hover {
    background: none;
  }

  .result__card .result__rank {
    width: calc(var(--space-8) + var(--space-3));
    padding: var(--space-3) var(--space-3) var(--space-3) 0;
    text-align: start;
    vertical-align: top;
  }

  .result__card .result__lot {
    padding: var(--space-3) 0;
  }

  .result__card tr:last-child > td {
    border-bottom: 0;
  }

  .result__place {
    display: flex;
    align-items: center;
    justify-content: center;
    width: var(--space-8);
    height: var(--space-8);
    border-radius: var(--radius-pill);
    background: var(--color-surface-2);
    font-weight: var(--font-weight-semibold);
  }

  .a-tr--highlighted .result__place {
    background: var(--color-accent);
    color: var(--color-on-accent);
  }

  .result__name {
    display: block;
    font-weight: var(--font-weight-medium);
  }

  .result__number {
    display: inline;
    margin-inline-end: var(--space-1);
    color: var(--color-text-2);
    font-weight: var(--font-weight-regular);
  }

  .result__won {
    display: inline-block;
    margin-inline-start: var(--space-1);
    padding: var(--space-0-5) var(--space-2);
    border-radius: var(--radius-pill);
    background: var(--color-accent-soft);
    color: var(--color-accent-fg);
    font-size: var(--font-size-sm);
    font-weight: var(--font-weight-semibold);
  }

  .result__under {
    display: flex;
    gap: var(--space-3);
    margin-top: var(--space-1);
    color: var(--color-text-2);
    font-size: var(--font-size-md);
  }

  .result__under strong {
    color: var(--color-text);
    font-weight: var(--font-weight-medium);
  }
}

.result__header {
  display: flex;
  flex-direction: column;
  gap: var(--space-1-5);
}

.result__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.result__public {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-xs);
  align-self: flex-start;
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

.result__card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.result__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}

.result__name {
  overflow-wrap: anywhere;
}

.result__console {
  margin-inline-start: var(--space-0-5);
  vertical-align: middle;
}

/* A long custom type ends in an ellipsis and leaves the room to the lot's name. */
.result__type {
  max-width: 180px;
}

.result__h2 {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}
</style>
