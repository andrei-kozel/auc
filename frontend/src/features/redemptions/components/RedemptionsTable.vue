<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import {
  ABanner,
  AButton,
  ACheckbox,
  AEmptyState,
  AModal,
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
import { useSettingsStore } from '@/features/settings/store'
import { commandErrorMessage } from '@/features/auction/commandErrors'
import { createReloader } from '@/shared/lib/reloader'
import { redemptionsApi } from '../api'
import { actionErrorText, skippedSummary, stateText, twitchText } from '../wording'

/**
 * One list of the redemptions page (M3-05, M3-06): newest first, 50 a page, multi-select →
 * Accept / Refund with a result summary (skipped rows explained). Refetches on `redemptions`.
 */
const props = defineProps<{ view: RedemptionView }>()
const emit = defineEmits<{ unsettled: [count: number] }>()

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const settings = useSettingsStore()
const hideAmounts = computed(() => settings.effectiveHideAmounts)

const items = shallowRef<Redemption[]>([])
const nextCursor = ref<string | undefined>()
const status = ref<'loading' | 'ready' | 'error'>('loading')
const loadingMore = ref(false)
const selected = ref<ReadonlySet<string>>(new Set())
/** Pages loaded so far ("Load more"): a refetch reloads all of them (review M3). */
const pages = ref(1)

/** The first `pages` pages, following the cursors. */
async function fetchLoaded(): Promise<RedemptionList> {
  const first = await redemptionsApi.list(props.view)
  const all = [...(first.items ?? [])]
  let cursor = first.nextCursor || undefined
  for (let page = 1; page < pages.value && cursor; page++) {
    const next = await redemptionsApi.list(props.view, cursor)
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
    items.value = list.items
    nextCursor.value = list.nextCursor
    emit('unsettled', list.unsettled ?? 0)
    // Rows that are gone (settled, refunded) leave the selection; while the confirm dialog is
    // open the selection it asks about is frozen anyway.
    if (asking.value === null) {
      const ids = new Set(items.value.map((r) => r.id))
      selected.value = new Set([...selected.value].filter((id) => ids.has(id)))
    }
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
  try {
    const list = await redemptionsApi.list(props.view, cursor)
    // A refetch still running counted the old number of pages: its answer is older.
    loader.invalidate()
    const known = new Set(items.value.map((r) => r.id))
    items.value = [...items.value, ...(list.items ?? []).filter((r) => !known.has(r.id))]
    nextCursor.value = list.nextCursor || undefined
    pages.value += 1
  } catch (error) {
    toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
  } finally {
    loadingMore.value = false
  }
}

let stopMessages: (() => void) | undefined
let stopOpen: (() => void) | undefined
onMounted(() => {
  void reload()
  // Bursts (one message per apply round of a large settle) are throttled.
  stopMessages = onRedemptions(() => loader.schedule())
  stopOpen = onRealtimeOpen(() => loader.schedule())
})
onBeforeUnmount(() => {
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

// ── actions ──
const asking = ref<RedemptionActionKind | null>(null)
/** The rows the confirm dialog asks about, frozen when it opens (review M3). */
const confirmIds = ref<string[]>([])
const acting = ref(false)
const result = shallowRef<RedemptionActionResult | null>(null)
const confirmOpen = computed({
  get: () => asking.value !== null,
  set: (value: boolean) => {
    if (!value && !acting.value) asking.value = null
  },
})

function ask(action: RedemptionActionKind) {
  if (selected.value.size === 0) return
  confirmIds.value = [...selected.value]
  asking.value = action
}

async function act() {
  const action = asking.value
  const ids = confirmIds.value
  if (!action || ids.length === 0) return
  acting.value = true
  try {
    // The server takes 1..500 ids per call.
    const total: RedemptionActionResult = { accepted: 0, refunded: 0, skipped: [] }
    for (let i = 0; i < ids.length; i += 500) {
      const part = await redemptionsApi.action(action, ids.slice(i, i + 500))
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
    selected.value = new Set()
    asking.value = null
    await reload()
  } catch (error) {
    toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
  } finally {
    acting.value = false
  }
}

const skippedLines = computed(() => {
  const current = result.value
  if (!current) return []
  const lines = skippedSummary(current.skipped, t, fmt.num)
  if (current.error)
    lines.push(t('redemptions.failedBecause', { reason: actionErrorText(current.error, t) }))
  return lines
})

function amountText(row: Redemption): string {
  return fmt.amount(row.amount, hideAmounts.value)
}
</script>

<template>
  <div class="redemptions-table">
    <ABanner
      v-if="result"
      :tone="result.error ? 'danger' : result.skipped.length ? 'warning' : 'success'"
      compact
      data-test="redemptions-result"
    >
      <span class="a-num">{{
        t('redemptions.result', {
          accepted: fmt.num(result.accepted),
          refunded: fmt.num(result.refunded),
        })
      }}</span>
      <span v-for="line in skippedLines" :key="line" class="redemptions-table__skip a-num">{{
        line
      }}</span>
      <template #actions>
        <AButton variant="ghost" size="sm" @click="result = null">{{
          t('redemptions.close')
        }}</AButton>
      </template>
    </ABanner>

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
    <template v-else>
      <div class="redemptions-table__bar" role="group" :aria-label="t('redemptions.title')">
        <span class="redemptions-table__selected a-num" aria-live="polite">{{
          t('redemptions.selected', { n: fmt.num(selected.size) }, selected.size)
        }}</span>
        <AButton
          variant="secondary"
          size="sm"
          icon-start="check"
          :disabled="selected.size === 0"
          data-test="redemptions-accept"
          @click="ask('accept')"
        >
          {{ t('redemptions.accept') }}
        </AButton>
        <AButton
          variant="secondary"
          size="sm"
          icon-start="undo"
          :disabled="selected.size === 0"
          data-test="redemptions-refund"
          @click="ask('refund')"
        >
          {{ t('redemptions.refund') }}
        </AButton>
      </div>

      <ATable :caption="t('redemptions.caption')" hide-caption density="compact" min-width="900px">
        <thead>
          <tr>
            <ATh width="40px">
              <ACheckbox
                :model-value="allSelected"
                :indeterminate="someSelected"
                data-test="redemptions-select-all"
                @update:model-value="toggleAll"
                ><span class="a-visually-hidden">{{ t('redemptions.selectAll') }}</span></ACheckbox
              >
            </ATh>
            <ATh width="140px">{{ t('redemptions.colTime') }}</ATh>
            <ATh>{{ t('redemptions.colViewer') }}</ATh>
            <ATh align="end" width="90px">{{ t('redemptions.colAmount') }}</ATh>
            <ATh>{{ t('redemptions.colMessage') }}</ATh>
            <ATh>{{ t('redemptions.colAuction') }}</ATh>
            <ATh>{{ t('redemptions.colState') }}</ATh>
            <ATh>{{ t('redemptions.colTwitch') }}</ATh>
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
                :model-value="selected.has(row.id)"
                data-test="redemption-select"
                @update:model-value="(on: boolean) => toggle(row.id, on)"
                ><span class="a-visually-hidden">{{
                  t('redemptions.selectRow', { nickname: row.nickname })
                }}</span></ACheckbox
              >
            </ATd>
            <ATd muted class="a-num">{{ fmt.dateTime(row.receivedAt) }}</ATd>
            <ATd
              ><strong class="redemptions-table__wrap">{{ row.nickname }}</strong></ATd
            >
            <ATd numeric>
              <span :class="{ 'a-hidden-amount': hideAmounts }" data-test="redemption-amount">{{
                amountText(row)
              }}</span>
            </ATd>
            <ATd class="redemptions-table__message">
              <span v-if="row.message" class="redemptions-table__wrap">{{ row.message }}</span>
              <em v-else class="redemptions-table__muted">{{ t('redemptions.noMessage') }}</em>
            </ATd>
            <ATd>
              <RouterLink
                v-if="row.auctionId"
                :to="`/history/${row.auctionId}`"
                class="redemptions-table__link redemptions-table__wrap"
                >{{ row.auctionName || '—' }}</RouterLink
              >
              <span v-else class="redemptions-table__muted">—</span>
            </ATd>
            <ATd data-test="redemption-state">{{ stateText(row, t) }}</ATd>
            <ATd data-test="redemption-twitch">
              <span>{{ twitchText(row, t).status }}</span>
              <span
                v-if="twitchText(row, t).error"
                class="redemptions-table__error"
                data-test="redemption-error"
                >{{ twitchText(row, t).error }}</span
              >
            </ATd>
          </ATr>
        </tbody>
      </ATable>

      <div v-if="nextCursor" class="redemptions-table__more">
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
    </template>

    <AModal
      v-model:open="confirmOpen"
      :title="
        asking
          ? t(
              `redemptions.confirmTitle.${asking}`,
              { n: fmt.num(confirmIds.length) },
              confirmIds.length,
            )
          : ''
      "
      :close-label="t('redemptions.close')"
      :icon="asking === 'refund' ? 'undo' : 'check'"
      icon-tone="warning"
      :persistent="acting"
    >
      <div class="redemptions-table__confirm" data-test="redemptions-confirm">
        <p v-if="asking">{{ t(`redemptions.confirmHint.${asking}`) }}</p>
        <p class="redemptions-table__final" role="note">{{ t('redemptions.final') }}</p>
        <div class="redemptions-table__confirm-actions">
          <AButton variant="ghost" :disabled="acting" @click="asking = null">{{
            t('redemptions.cancel')
          }}</AButton>
          <AButton :loading="acting" data-test="redemptions-confirm-submit" @click="act">
            {{ asking === 'refund' ? t('redemptions.refund') : t('redemptions.accept') }}
          </AButton>
        </div>
      </div>
    </AModal>
  </div>
</template>

<style scoped>
.redemptions-table,
.redemptions-table__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.redemptions-table__bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.redemptions-table__selected {
  flex: 1 1 auto;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.redemptions-table__skip {
  display: block;
  font-weight: var(--font-weight-regular);
}

.redemptions-table__message {
  max-width: 240px;
}

.redemptions-table__wrap {
  overflow-wrap: anywhere;
}

.redemptions-table__muted {
  color: var(--color-text-2);
}

.redemptions-table__link {
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-semibold);
}

.redemptions-table__error {
  display: block;
  color: var(--color-danger);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
}

.redemptions-table__more {
  display: flex;
  justify-content: center;
}

.redemptions-table__confirm {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.redemptions-table__final {
  padding: var(--space-2-5) var(--space-3-5);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
  font-weight: var(--font-weight-semibold);
}

.redemptions-table__confirm-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
}
</style>
