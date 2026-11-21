<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AButton,
  AIconButton,
  AInput,
  AModal,
  AProgress,
  ASegmented,
  ASelect,
  useToast,
} from '@/shared/ui'
import { MaxSplitParts, type Bid, type Lot } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { parseAmount } from '@/shared/lib/amount'
import { useCommand } from '../useCommand'
import { useSettingsStore } from '@/features/settings/store'
import { sourceLabel } from '../sources'
import { largestRemainder, parseSplit, splitProblem, type SplitRow } from '../split'

/**
 * Split bid (design 2, M1-06): suggestions parsed from the message, rows in points or percent,
 * Apply only when every row has a distinct lot, there are ≥ 2 rows and Σ = the bid amount.
 */
const props = defineProps<{ bid: Bid | undefined; lots: Lot[] }>()
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
const fmt = useFormat()
const { run, busy } = useCommand()
const toast = useToast()
const hideAmounts = computed(() => useSettingsStore().settings.display.hideAmounts)
const uid = useId()
const whyId = `split-why-${uid}`

interface Row {
  key: number
  lotId: string
  value: string
}

const mode = ref<'points' | 'percent'>('points')
const rows = ref<Row[]>([])
let nextKey = 1

const total = computed(() => props.bid?.amount ?? 0)
const suggestion = computed<SplitRow[]>(() =>
  props.bid ? parseSplit(props.bid.message ?? '', total.value, props.lots) : [],
)
/** Lots that still exist: a lot deleted elsewhere makes its row invalid (QA BUG-11). */
const knownLots = computed(() => new Set(props.lots.map((lot) => lot.id)))
function liveLot(lotId: string): string | undefined {
  return lotId && knownLots.value.has(lotId) ? lotId : undefined
}

const lotOptions = computed(() =>
  props.lots.map((lot) => ({ value: lot.id, label: `#${lot.number} ${lot.name}` })),
)

function row(lotId = '', value = ''): Row {
  return { key: nextKey++, lotId, value }
}

function useSuggestion() {
  mode.value = 'points'
  const rowsFromMessage = suggestion.value.map((r) => row(r.lotId ?? '', String(r.amount)))
  while (rowsFromMessage.length < 2) rowsFromMessage.push(row())
  rows.value = rowsFromMessage
}

watch(open, (isOpen) => {
  if (isOpen) useSuggestion()
})

// The bid was placed, split or deleted elsewhere (another tab, a moderator): close with a notice.
// While our own split is in flight its events may arrive first; that is not "elsewhere".
watch(
  () => props.bid,
  (bid, previous) => {
    if (open.value && previous && !bid && !busy.value) {
      open.value = false
      toast.show({ message: t('split.vanished') })
    }
  },
)

/** Points per row (percent rows converted with largest remainder when they sum to 100). */
const points = computed<(number | undefined)[]>(() => {
  if (mode.value === 'points') return rows.value.map((r) => parseAmount(r.value))
  const percents = rows.value.map((r) => {
    const value = Number(r.value.trim().replace(',', '.'))
    return r.value.trim() && Number.isFinite(value) && value >= 0 ? value : undefined
  })
  if (percents.some((p) => p === undefined)) return percents.map(() => undefined)
  const sum = percents.reduce<number>((s, p) => s + (p ?? 0), 0)
  if (Math.abs(sum - 100) < 1e-9) return largestRemainder(percents as number[], total.value)
  return percents.map((p) => Math.floor(((p ?? 0) * total.value) / 100))
})

const assigned = computed(() => points.value.reduce<number>((s, p) => s + (p ?? 0), 0))
const left = computed(() => total.value - assigned.value)
const problem = computed(() =>
  splitProblem(
    rows.value.map((r, i) => ({ lotId: liveLot(r.lotId), amount: points.value[i] })),
    total.value,
  ),
)
const why = computed(() => {
  switch (problem.value) {
    case undefined:
      return t('split.ready', {
        total: fmt.amount(total.value, hideAmounts.value),
        lots: fmt.count('lots', rows.value.length),
      })
    case 'tooMany':
      return t('split.problems.tooMany', { max: MaxSplitParts })
    case 'sum':
      return t('split.problems.sum', { total: fmt.amount(total.value, hideAmounts.value) })
    default:
      return t(`split.problems.${problem.value}`)
  }
})

function share(index: number): string {
  const p = points.value[index]
  if (p === undefined || total.value <= 0) return '—'
  return t('split.share', { percent: fmt.pct((p / total.value) * 100) })
}

function setMode(next: 'points' | 'percent') {
  if (next === mode.value) return
  // Carry the current values over so switching does not lose work.
  rows.value = rows.value.map((r, i) => {
    const p = points.value[i]
    if (p === undefined) return { ...r, value: '' }
    const value =
      next === 'percent'
        ? String(Math.round((p / Math.max(1, total.value)) * 10000) / 100)
        : String(p)
    return { ...r, value }
  })
  mode.value = next
}

function addRow() {
  if (rows.value.length < MaxSplitParts) rows.value = [...rows.value, row()]
}

function removeRow(key: number) {
  rows.value = rows.value.filter((r) => r.key !== key)
}

function setLot(key: number, lotId: string | undefined) {
  rows.value = rows.value.map((r) => (r.key === key ? { ...r, lotId: lotId ?? '' } : r))
}

function setValue(key: number, value: string | number) {
  rows.value = rows.value.map((r) => (r.key === key ? { ...r, value: String(value) } : r))
}

async function apply() {
  if (!props.bid || problem.value) return
  const parts = rows.value.map((r, i) => ({ lotId: r.lotId, amount: points.value[i] ?? 0 }))
  if (await run('queue.split', { bidId: props.bid.id, parts })) open.value = false
}

const modeOptions = computed(() => [
  { value: 'points' as const, label: t('split.modePoints') },
  { value: 'percent' as const, label: t('split.modePercent') },
])

const sourceText = computed(() => sourceLabel(props.bid?.source ?? '', t))
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('split.title')"
    :close-label="t('split.close')"
    size="md"
    icon="split"
    :persistent="busy"
  >
    <div v-if="bid" class="split">
      <div class="split__bid">
        <div class="split__who">
          <p>
            <strong>{{ bid.nickname }}</strong>
            <span class="split__muted">
              · {{ sourceText }} · <span class="a-num">{{ fmt.time(bid.createdAt) }}</span></span
            >
          </p>
          <p v-if="bid.message" class="split__message">“{{ bid.message }}”</p>
          <p v-else class="split__message split__muted">{{ t('split.noMessage') }}</p>
        </div>
        <div class="split__total">
          <p
            class="split__total-value a-num"
            :class="{ 'a-hidden-amount': hideAmounts }"
            data-test="split-total"
          >
            {{ fmt.amount(total, hideAmounts) }}
          </p>
          <p class="split__muted">{{ t('split.toSplit') }}</p>
        </div>
      </div>

      <div v-if="suggestion.length" class="split__suggestion" data-test="split-suggestion">
        <span class="split__suggestion-label">{{ t('split.parsed') }}</span>
        <span
          v-for="(s, i) in suggestion"
          :key="i"
          class="split__chip a-num"
          :class="{ 'a-hidden-amount': hideAmounts }"
        >
          {{
            s.lotId
              ? (lots.find((l) => l.id === s.lotId)?.name ?? s.target)
              : t('split.unknownLot', { name: s.target })
          }}
          · {{ fmt.amount(s.amount, hideAmounts) }}
        </span>
        <AButton variant="ghost" size="sm" @click="useSuggestion">{{
          t('split.useSuggestion')
        }}</AButton>
      </div>

      <div class="split__mode">
        <p class="split__label">{{ t('split.splitInto') }}</p>
        <ASegmented
          :model-value="mode"
          :options="modeOptions"
          :label="t('split.mode')"
          size="sm"
          @update:model-value="(v) => v && setMode(v)"
        />
      </div>

      <ol class="split__rows" :aria-label="t('split.rowsLabel')">
        <li v-for="(r, i) in rows" :key="r.key" class="split__row" data-test="split-row">
          <div class="split__row-lot">
            <ASelect
              :model-value="r.lotId || undefined"
              :options="lotOptions"
              :error="r.lotId && !liveLot(r.lotId) ? t('split.lotGone') : undefined"
              :label="`${t('split.row', { n: i + 1 })}: ${t('split.lot')}`"
              hide-label
              :placeholder="t('split.chooseLot')"
              size="sm"
              @update:model-value="(v) => setLot(r.key, v)"
            />
          </div>
          <div class="split__row-value">
            <AInput
              :model-value="r.value"
              :label="`${t('split.row', { n: i + 1 })}: ${mode === 'points' ? t('split.points') : t('split.percent')}`"
              hide-label
              inputmode="decimal"
              numeric
              size="sm"
              @update:model-value="(v) => setValue(r.key, v)"
            />
          </div>
          <span class="split__share a-num">{{ share(i) }}</span>
          <AIconButton
            icon="x"
            variant="ghost"
            size="sm"
            :label="t('split.removeRow', { n: i + 1 })"
            @click="removeRow(r.key)"
          />
        </li>
      </ol>
      <AButton
        variant="ghost"
        size="sm"
        icon-start="plus"
        :disabled="rows.length >= MaxSplitParts"
        data-test="split-add-row"
        @click="addRow"
      >
        {{ t('split.addRow') }}
      </AButton>

      <div class="split__remaining">
        <span>{{ t('split.remaining') }}</span>
        <span
          class="split__remaining-value a-num"
          :class="{ 'a-hidden-amount': hideAmounts }"
          data-test="split-remaining"
        >
          {{
            left >= 0
              ? t('split.remainingValue', {
                  left: fmt.amount(left, hideAmounts),
                  total: fmt.amount(total, hideAmounts),
                })
              : t('split.over', { over: fmt.amount(-left, hideAmounts) })
          }}
        </span>
      </div>
      <AProgress
        :value="Math.max(0, Math.min(total, assigned))"
        :max="Math.max(1, total)"
        :label="t('split.remaining')"
        :tone="left < 0 ? 'danger' : 'accent'"
        size="sm"
      />

      <div class="split__footer">
        <p
          :id="whyId"
          class="split__why"
          :class="{ 'split__why--ok': !problem }"
          aria-live="polite"
          data-test="split-why"
        >
          {{ why }}
        </p>
        <AButton variant="ghost" :disabled="busy" @click="open = false">{{
          t('split.cancel')
        }}</AButton>
        <AButton
          :disabled="Boolean(problem)"
          :loading="busy"
          :aria-describedby="whyId"
          data-test="split-apply"
          @click="apply"
        >
          {{ t('split.apply') }}
        </AButton>
      </div>
    </div>
  </AModal>
</template>

<style scoped>
.split {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.split__bid {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-inner);
  background: var(--color-surface-2);
}

.split__who {
  min-width: 0;
}

.split__message {
  margin-top: var(--space-1);
  overflow-wrap: anywhere;
}

.split__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.split__total {
  flex: 0 0 auto;
  text-align: right;
}

.split__total-value {
  font-family: var(--font-display);
  font-size: var(--font-size-7xl);
  font-weight: var(--font-weight-bold);
  line-height: 1.1;
}

.split__suggestion {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1-5);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-md);
  background: var(--color-info-soft);
  color: var(--color-info);
  font-size: var(--font-size-md);
}

.split__suggestion-label {
  font-weight: var(--font-weight-bold);
}

.split__chip {
  padding: 0 var(--space-2);
  border-radius: var(--radius-pill);
  background: var(--color-surface);
  color: var(--color-text);
  line-height: 24px;
}

.split__mode {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}

.split__label {
  font-weight: var(--font-weight-semibold);
}

.split__rows {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  max-height: 320px;
  margin: 0;
  padding: 0;
  overflow-y: auto;
  list-style: none;
}

.split__row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.split__row-lot {
  flex: 1 1 auto;
  min-width: 0;
}

.split__row-value {
  flex: 0 0 110px;
}

.split__share {
  flex: 0 0 64px;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
  text-align: right;
}

.split__remaining {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  font-weight: var(--font-weight-semibold);
}

.split__remaining-value {
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
}

.split__footer {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-2);
}

.split__why {
  flex: 1 1 200px;
  color: var(--color-warning);
  font-size: var(--font-size-md);
}

.split__why--ok {
  color: var(--color-success);
}
</style>
