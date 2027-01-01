<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import {
  ABanner,
  AButton,
  AButtonRow,
  ACheckbox,
  AEmptyState,
  ASkeleton,
  ATable,
  ATd,
  ATh,
  ATr,
  useToast,
} from '@/shared/ui'
import type {
  Redemption,
  RedemptionList,
  RedemptionActionKind,
  RedemptionActionResult,
  RedemptionView,
} from '@/shared/api/contract'
import { onRealtimeOpen, onRedemptions } from '@/shared/api/ws'
import { useFormat } from '@/shared/i18n/format'
import { useShortDate } from '@/shared/i18n/shortDate'
import { useSettingsStore } from '@/features/settings/store'
import { commandErrorMessage } from '@/features/auction/commandErrors'
import { createReloader } from '@/shared/lib/reloader'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'
import { redemptionsApi } from '../api'
import { isOpen, type RedemptionQuestion } from '../selection'
import { notReachedText, stateText, twitchText } from '../wording'
import ConfirmRedemptions from './ConfirmRedemptions.vue'
import RedemptionCard from './RedemptionCard.vue'
import RedemptionsBar from './RedemptionsBar.vue'
import RedemptionsResult from './RedemptionsResult.vue'

/**
 * One list of the redemptions page (M3-05, M3-06): newest first, 50 a page, multi-select →
 * Accept / Refund with a result summary (skipped rows explained). Refetches on `redemptions`.
 * A table on wide screens; below them cards, with the actions in a bar at the bottom (PG-03).
 */
const props = withDefaults(
  defineProps<{
    view: RedemptionView
    /** The tab shows this list: a hidden list does not refetch until it is shown (review L34). */
    active?: boolean
  }>(),
  { active: true },
)
const emit = defineEmits<{ unsettled: [count: number] }>()

const { t } = useI18n()
const fmt = useFormat()
const shortDate = useShortDate()
const toast = useToast()
const settings = useSettingsStore()
const hideAmounts = computed(() => settings.effectiveHideAmounts)
/** The table's seven columns fit from 900 px (DT-04); narrower they were off the screen (PG-03). */
const wide = useMediaQuery('(min-width: 900px)')

const items = shallowRef<Redemption[]>([])
const nextCursor = ref<string | undefined>()
const status = ref<'loading' | 'ready' | 'error'>('loading')
const loadingMore = ref(false)
const selected = ref<ReadonlySet<string>>(new Set())
/** Pages loaded so far ("Load more"): a refetch reloads all of them (review M3). */
const pages = ref(1)
/** Bumped whenever a refetch replaces the rows: a "Load more" from before is stale (M24). */
let epoch = 0
/** Refetches running now (a "Load more" answering meanwhile must not race them). */
let fetching = 0
/** Aborts every list request when the page goes away (review M24). */
const requests = new AbortController()

/** The first `pages` pages, following the cursors. */
async function fetchLoaded(): Promise<RedemptionList> {
  fetching += 1
  try {
    return await fetchPages()
  } finally {
    fetching -= 1
  }
}

async function fetchPages(): Promise<RedemptionList> {
  const signal = requests.signal
  const first = await redemptionsApi.list(props.view, undefined, signal)
  const all = [...(first.items ?? [])]
  let cursor = first.nextCursor || undefined
  for (let page = 1; page < pages.value && cursor; page++) {
    const next = await redemptionsApi.list(props.view, cursor, signal)
    all.push(...(next.items ?? []))
    cursor = next.nextCursor || undefined
  }
  const seen = new Set<string>()
  const items = all.filter((row) => !seen.has(row.id) && seen.add(row.id))
  return { ...first, items, ...(cursor ? { nextCursor: cursor } : { nextCursor: undefined }) }
}

const loader = createReloader(
  fetchLoaded,
  (list) => {
    epoch += 1
    items.value = list.items
    nextCursor.value = list.nextCursor
    emit('unsettled', list.unsettled ?? 0)
    // Rows that are gone (settled, refunded) leave the selection. The confirm dialog asks about
    // its own frozen copy (question), so this is safe while it is open too (review M26).
    const ids = new Set(items.value.map((r) => r.id))
    selected.value = new Set([...selected.value].filter((id) => ids.has(id)))
    status.value = 'ready'
  },
  () => {
    if (status.value !== 'ready') status.value = 'error'
  },
)

function reload(): Promise<void> {
  if (status.value !== 'ready') status.value = 'loading'
  return loader.load().catch(() => {})
}

async function loadMore() {
  const cursor = nextCursor.value
  if (!cursor || loadingMore.value) return
  loadingMore.value = true
  const mine = epoch
  try {
    const list = await redemptionsApi.list(props.view, cursor, requests.signal)
    if (mine !== epoch || fetching > 0) {
      // A refetch replaced the rows meanwhile, or is still out (review M24): this page may
      // continue an older list. Count it and refetch every page instead of appending rows from
      // a stale cursor (dropping the refetch instead would lose the change it was fetching).
      pages.value += 1
      await reload()
      return
    }
    const known = new Set(items.value.map((r) => r.id))
    items.value = [...items.value, ...(list.items ?? []).filter((r) => !known.has(r.id))]
    nextCursor.value = list.nextCursor || undefined
    pages.value += 1
  } catch (error) {
    if (requests.signal.aborted) return // the page went away: nothing to tell
    toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
  } finally {
    loadingMore.value = false
  }
}

/** A message arrived while this list was hidden: refetch when it is shown (review L34). */
let stale = false
function changed() {
  if (props.active) loader.schedule()
  else stale = true
}
watch(
  () => props.active,
  (active) => {
    if (active && stale) {
      stale = false
      loader.schedule()
    }
  },
)

let stopMessages: (() => void) | undefined
let stopOpen: (() => void) | undefined
onMounted(() => {
  void reload()
  // Bursts (one message per apply round of a large settle) are throttled.
  stopMessages = onRedemptions(changed)
  stopOpen = onRealtimeOpen(changed)
})
onBeforeUnmount(() => {
  requests.abort()
  loader.dispose()
  stopMessages?.()
  stopOpen?.()
})

// ── selection ──
const allSelected = computed(
  () => items.value.length > 0 && items.value.every((r) => selected.value.has(r.id)),
)
const someSelected = computed(() => selected.value.size > 0 && !allSelected.value)

function toggleAll(on: boolean) {
  selected.value = on ? new Set(items.value.map((r) => r.id)) : new Set()
}

function toggle(id: string, on: boolean) {
  const next = new Set(selected.value)
  if (on) next.add(id)
  else next.delete(id)
  selected.value = next
}

const selectedRows = computed(() => items.value.filter((row) => selected.value.has(row.id)))
const openSelected = computed(() => selectedRows.value.filter(isOpen).length)
const barHeight = ref(0)
/** The table's own line: how many are ticked, and how many of them can still be changed. */
const selectedText = computed(() => {
  const n = selectedRows.value.length
  if (n === 0) return t('redemptions.tickHint')
  const text = t('redemptions.selected', { n: fmt.num(n) }, n)
  if (openSelected.value === n) return text
  const rest =
    openSelected.value === 0
      ? t('redemptions.noneOpen')
      : t('redemptions.someOpen', { n: fmt.num(openSelected.value) })
  return `${text} · ${rest}`
})

// ── actions ──
const asking = ref(false)
/** What the confirm dialog asks about, frozen when it opens (review M3). */
const question = shallowRef<RedemptionQuestion | null>(null)
const acting = ref(false)
const result = shallowRef<RedemptionActionResult | null>(null)
/** The request error that stopped a bulk action after some chunks went through (M23). */
const resultFailure = shallowRef<unknown>(null)
const confirmOpen = computed({
  get: () => asking.value,
  set: (value: boolean) => {
    if (!value && !acting.value) asking.value = false
  },
})

function ask(action: RedemptionActionKind) {
  const rows = selectedRows.value.filter(isOpen)
  if (rows.length === 0) return
  question.value = { action, rows, left: selectedRows.value.length - rows.length }
  asking.value = true
}

const root = ref<HTMLElement>()
const resultEl = ref<InstanceType<typeof RedemptionsResult>>()
/** The bar of the cards: while something is ticked, or a result is to be read. */
const barShown = computed(
  () => !wide.value && (selectedRows.value.length > 0 || result.value !== null),
)

/** The buttons that had the focus are gone: it goes to what they did. */
async function focusResult() {
  await nextTick()
  await nextTick()
  resultEl.value?.focus()
}

function closeResult() {
  result.value = null
  root.value?.focus({ preventScroll: true })
}

async function act() {
  if (!question.value || acting.value) return
  const { action } = question.value
  const ids = question.value.rows.map((row) => row.id)
  acting.value = true
  // The server takes 1..500 ids per call.
  const total: RedemptionActionResult = { accepted: 0, refunded: 0, skipped: [] }
  let stoppedBy: unknown = null
  try {
    for (let i = 0; i < ids.length; i += 500) {
      let part: RedemptionActionResult
      try {
        part = await redemptionsApi.action(action, ids.slice(i, i + 500))
      } catch (error) {
        // Nothing committed yet: the dialog stays, so the same rows can be tried again.
        if (i === 0) throw error
        // A later chunk failed (review M23): earlier chunks are done on Twitch. Show them, and
        // the rest as not done, instead of offering to send the committed ids again.
        stoppedBy = error
        total.skipped.push(...ids.slice(i).map((id) => ({ id, reason: notDone(action) })))
        break
      }
      total.accepted += part.accepted
      total.refunded += part.refunded
      total.skipped.push(...(part.skipped ?? []))
      // A refund of live bids stopped part way: the rest of the ids are not sent.
      if (part.error) {
        total.error = part.error
        total.skipped.push(...ids.slice(i + 500).map((id) => ({ id, reason: 'failed' })))
        break
      }
    }
    result.value = total
    resultFailure.value = stoppedBy
    selected.value = new Set()
    asking.value = false
    void focusResult()
    await reload()
  } catch (error) {
    toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
  } finally {
    acting.value = false
  }
}

/**
 * The skip reason for rows a failed request did not get to: `failed` reads "not refunded: the
 * refund stopped part way", `not_sent` "not accepted: accepting stopped part way".
 */
function notDone(action: RedemptionActionKind): string {
  return action === 'refund' ? 'failed' : 'not_sent'
}

/** The status of every row, worked out once per change (not three times a row). */
const standings = computed(
  () =>
    new Map(
      items.value.map((row) => [
        row.id,
        { ...twitchText(row, t), notReached: notReachedText(row, t), open: isOpen(row) },
      ]),
    ),
)

function amountText(row: Redemption): string {
  return fmt.amount(row.amount, hideAmounts.value)
}
</script>

<template>
  <div
    ref="root"
    class="redemptions-table"
    tabindex="-1"
    :class="{ 'redemptions-table--bar': barShown }"
    :style="{ '--bar-height': `${barHeight}px` }"
  >
    <RedemptionsResult
      v-if="wide && result"
      ref="resultEl"
      :result="result"
      :failure="resultFailure"
      @close="closeResult"
    />

    <div
      v-if="status === 'loading'"
      aria-busy="true"
      :aria-label="t('redemptions.loading')"
      class="redemptions-table__loading"
    >
      <ASkeleton v-for="n in 5" :key="n" shape="block" height="40px" />
    </div>
    <ABanner v-else-if="status === 'error'" tone="danger" compact>
      {{ t('redemptions.loadFailed') }}
      <template #actions>
        <AButton variant="secondary" size="sm" @click="reload">{{ t('common.retry') }}</AButton>
      </template>
    </ABanner>
    <AEmptyState
      v-else-if="items.length === 0"
      :title="view === 'unsettled' ? t('redemptions.emptyUnsettled') : t('redemptions.emptyRecent')"
      :description="
        view === 'unsettled'
          ? t('redemptions.emptyUnsettledHint')
          : t('redemptions.emptyRecentHint')
      "
      icon="coins"
      :heading-level="2"
      compact
      data-test="redemptions-empty"
    />
    <template v-else-if="wide">
      <div
        class="redemptions-table__bar"
        :class="{ 'redemptions-table__bar--on': selectedRows.length > 0 }"
        role="group"
        :aria-label="t('redemptions.title')"
      >
        <span class="redemptions-table__selected a-num" aria-live="polite">{{ selectedText }}</span>
        <AButtonRow v-if="selectedRows.length" stack align="end" class="redemptions-table__do">
          <AButton
            variant="secondary"
            size="sm"
            icon-start="check"
            :disabled="openSelected === 0"
            data-test="redemptions-accept"
            @click="ask('accept')"
          >
            {{ t('redemptions.accept') }}
          </AButton>
          <AButton
            variant="secondary"
            size="sm"
            icon-start="undo"
            :disabled="openSelected === 0"
            data-test="redemptions-refund"
            @click="ask('refund')"
          >
            {{ t('redemptions.refund') }}
          </AButton>
        </AButtonRow>
      </div>

      <ATable :caption="t('redemptions.caption')" hide-caption density="compact">
        <thead>
          <tr>
            <ATh width="40px">
              <ACheckbox
                class="redemptions-table__check"
                :model-value="allSelected"
                :indeterminate="someSelected"
                data-test="redemptions-select-all"
                @update:model-value="toggleAll"
                ><span class="a-visually-hidden">{{ t('redemptions.selectAll') }}</span></ACheckbox
              >
            </ATh>
            <ATh width="1px">{{ t('redemptions.colTime') }}</ATh>
            <ATh width="19%">{{ t('redemptions.colViewer') }}</ATh>
            <ATh align="end" width="1px">{{ t('redemptions.colAmount') }}</ATh>
            <ATh width="26%">{{ t('redemptions.colMessage') }}</ATh>
            <ATh width="22%">{{ t('redemptions.colAuction') }}</ATh>
            <ATh width="16%">{{ t('redemptions.colStatus') }}</ATh>
          </tr>
        </thead>
        <tbody>
          <ATr
            v-for="row in items"
            :key="row.id"
            :selected="selected.has(row.id)"
            data-test="redemption-row"
          >
            <ATd>
              <ACheckbox
                class="redemptions-table__check"
                :model-value="selected.has(row.id)"
                data-test="redemption-select"
                @update:model-value="(on: boolean) => toggle(row.id, on)"
                ><span class="a-visually-hidden">{{
                  t('redemptions.selectRow', { nickname: row.nickname })
                }}</span></ACheckbox
              >
            </ATd>
            <ATd
              muted
              class="a-num redemptions-table__time"
              :title="fmt.dateTime(row.receivedAt)"
              >{{ shortDate(row.receivedAt) }}</ATd
            >
            <ATd class="redemptions-table__cell"
              ><strong class="redemptions-table__cut" :title="row.nickname">{{
                row.nickname
              }}</strong></ATd
            >
            <ATd numeric class="redemptions-table__amount">
              <span :class="{ 'a-hidden-amount': hideAmounts }" data-test="redemption-amount">{{
                amountText(row)
              }}</span>
            </ATd>
            <ATd class="redemptions-table__cell">
              <span v-if="row.message" class="redemptions-table__cut" :title="row.message">{{
                row.message
              }}</span>
              <span v-else class="redemptions-table__cut redemptions-table__muted">{{
                t('redemptions.noMessage')
              }}</span>
            </ATd>
            <ATd class="redemptions-table__cell">
              <RouterLink
                v-if="row.auctionId"
                :to="`/history/${row.auctionId}`"
                class="redemptions-table__link redemptions-table__cut"
                :title="row.auctionName"
                >{{ row.auctionName || '—' }}</RouterLink
              >
              <!-- Why it is in no auction: the usual case needs no word. -->
              <span
                v-if="standings.get(row.id)?.notReached"
                class="redemptions-table__muted"
                :title="stateText(row, t)"
                data-test="redemption-state"
                >{{ standings.get(row.id)?.notReached }}</span
              >
            </ATd>
            <ATd>
              <span
                :class="
                  standings.get(row.id)?.open
                    ? 'redemptions-table__open'
                    : 'redemptions-table__muted'
                "
                data-test="redemption-twitch"
                >{{ standings.get(row.id)?.status }}</span
              >
              <span
                v-if="standings.get(row.id)?.error"
                class="redemptions-table__error"
                data-test="redemption-error"
                >{{ standings.get(row.id)?.error }}</span
              >
            </ATd>
          </ATr>
        </tbody>
      </ATable>
    </template>
    <ul v-else class="redemptions-table__cards" :aria-label="t('redemptions.caption')">
      <RedemptionCard
        v-for="row in items"
        :key="row.id"
        :row="row"
        :hide-amounts="hideAmounts"
        :selected="selected.has(row.id)"
        @update:selected="(on: boolean) => toggle(row.id, on)"
      />
    </ul>

    <div v-if="status === 'ready' && nextCursor" class="redemptions-table__more">
      <AButton
        variant="secondary"
        size="sm"
        :loading="loadingMore"
        data-test="redemptions-more"
        @click="loadMore"
      >
        {{ t('redemptions.loadMore') }}
      </AButton>
    </div>

    <RedemptionsBar
      v-if="barShown"
      :rows="selectedRows"
      :all="allSelected"
      :hide-amounts="hideAmounts"
      @ask="ask"
      @all="toggleAll"
      @height="(px) => (barHeight = px)"
    >
      <template #result>
        <RedemptionsResult
          v-if="result"
          ref="resultEl"
          :result="result"
          :failure="resultFailure"
          @close="closeResult"
        />
      </template>
    </RedemptionsBar>

    <ConfirmRedemptions
      v-if="question"
      v-model:open="confirmOpen"
      :question="question"
      :hide-amounts="hideAmounts"
      :busy="acting"
      @confirm="act"
      @cancel="asking = false"
    />
  </div>
</template>

<style scoped>
.redemptions-table,
.redemptions-table__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

/* One height with and without the buttons, so that ticking a row moves nothing. */
.redemptions-table__bar {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-height: var(--control-height-sm);
}

/* Rows far down can be ticked as well: what to do with them comes along. */
.redemptions-table__bar--on {
  position: sticky;
  top: 0;
  z-index: var(--z-sticky);
  margin: calc(-1 * var(--space-2)) 0;
  padding: var(--space-2) 0;
  background: var(--color-surface);
}

.redemptions-table__check {
  vertical-align: middle;
  scroll-margin-top: calc(var(--control-height-md) + var(--space-3));
}

.redemptions-table__do {
  flex: 1 1 0;
}

/* The box alone is 20 px high: less than a mouse target needs (UX-22).
   Touch screens have their own, larger size. */
@media not (pointer: coarse) {
  .redemptions-table__check {
    min-height: var(--space-6);
  }
}

.redemptions-table__selected {
  flex: 1 1 auto;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.redemptions-table__time,
.redemptions-table__amount {
  white-space: nowrap;
}

/* The column's share of the table, whatever is in it. */
.redemptions-table__cell {
  max-width: 0;
}

/* One line; the title has the rest. Where nothing hovers, and in the row the keyboard is on, the
   text is whole. */
.redemptions-table__cut {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

tr:has(:focus-visible) .redemptions-table__cut {
  overflow-wrap: anywhere;
  white-space: normal;
}

@media (hover: none) {
  .redemptions-table__cut {
    overflow-wrap: anywhere;
    white-space: normal;
  }
}

.redemptions-table__open {
  font-weight: var(--font-weight-medium);
}

.redemptions-table__muted {
  color: var(--color-text-2);
}

.redemptions-table__link {
  line-height: var(--control-height-xs);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

.redemptions-table__error {
  display: block;
  color: var(--color-danger);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.redemptions-table__more {
  display: flex;
  justify-content: center;
}

.redemptions-table:focus {
  outline: none;
}

/* The phone's bar is over the page: the end of the list can be scrolled out from under it. */
@media (max-width: 640px) {
  .redemptions-table--bar {
    padding-bottom: var(--bar-height);
  }
}

.redemptions-table__cards {
  margin: 0;
  padding: 0;
  list-style: none;
}
</style>
