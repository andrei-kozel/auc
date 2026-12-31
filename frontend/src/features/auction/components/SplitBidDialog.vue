<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AButton,
  AButtonRow,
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
import { useInlineForms } from '../useBoardLayout'
import { useSettingsStore } from '@/features/settings/store'
import { sourceLabel } from '../sources'
import {
  evenPercents,
  largestRemainder,
  parsePercent,
  parseSplit,
  splitModes,
  splitProblem,
  toPercents,
  type SplitMode,
  type SplitRow,
} from '../split'
import { useCapabilities } from '../useCapabilities'

/**
 * Split bid (design 2, M1-06): suggestions parsed from the message, rows in points or percent,
 * Apply only when every row has a distinct lot, there are ≥ 2 rows and Σ = the bid amount.
 * With "Hide amounts" on the dialog works in percent only and never shows anything from which the
 * bid amount can be worked out (raw points, a share of the total, the progress maximum).
 * A viewer without View amounts gets the bid without its amount (m4-design §6.3); the command
 * needs points per part, so the dialog only says why it cannot split (`splitModes`).
 */
const props = defineProps<{ bid: Bid | undefined; lots: Lot[] }>()
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
/** With a mouse the first field has the focus; on a phone it would bring up the keyboard. */
const inlineForms = useInlineForms()
const fmt = useFormat()
const { run, busy } = useCommand()
const toast = useToast()
const caps = useCapabilities()
const settings = useSettingsStore()
/**
 * Per-bid amounts masked: Hide amounts, no View amounts, or a bid that came without its amount.
 * The last covers the moment between an `access` granting View amounts and the full snapshot,
 * which arrive separately: the permission is there, the amount is not yet.
 */
const hideAmounts = computed(
  () =>
    caps.hideBidAmounts(settings.effectiveHideAmounts) ||
    (props.bid !== undefined && props.bid.amount === undefined),
)
const uid = useId()
const whyId = `split-why-${uid}`

interface Row {
  key: number
  lotId: string
  value: string
}

const mode = ref<SplitMode>('points')
const rows = ref<Row[]>([])
let nextKey = 1

const total = computed(() => props.bid?.amount ?? 0)
/** What this viewer can split by; none when the bid came without its amount. */
const modes = computed(() => splitModes(props.bid?.amount, hideAmounts.value))
const unavailable = computed(() => props.bid !== undefined && modes.value.length === 0)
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

/**
 * Percentages to prefill while amounts are hidden. Written percentages are kept and "rest"/even
 * rows share what is left equally; rows with written points get no value, because their share of
 * the bid would reveal its amount.
 */
function hiddenValues(rows: SplitRow[]): string[] {
  if (rows.some((r) => r.pointsWritten)) return rows.map(() => '')
  const written = rows.reduce((s, r) => s + (r.percent ?? 0), 0)
  const even = evenPercents(
    rows.filter((r) => r.percent === undefined).length,
    Math.max(0, 100 - written),
  )
  let e = 0
  return rows.map((r) => String(r.percent ?? even[e++] ?? ''))
}

function useSuggestion() {
  mode.value = modes.value[0] ?? 'percent'
  const values = hideAmounts.value
    ? hiddenValues(suggestion.value)
    : suggestion.value.map((r) => String(r.amount))
  const rowsFromMessage = suggestion.value.map((r, i) => row(r.lotId ?? '', values[i] ?? ''))
  while (rowsFromMessage.length < 2) rowsFromMessage.push(row())
  rows.value = rowsFromMessage
}

watch(open, (isOpen) => {
  if (isOpen) useSuggestion()
})

// The amount arrived while the dialog is open (View amounts granted): build the form now, in
// the modes the viewer has gained, from the message's suggestion.
watch(unavailable, (now, was) => {
  if (open.value && was && !now) useSuggestion()
})

// Amounts hidden from another tab while the dialog is open: leave points mode at once.
watch(hideAmounts, (hidden) => {
  if (hidden && open.value && mode.value === 'points') setMode('percent')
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
  const percents = rows.value.map((r) => parsePercent(r.value))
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
      return mode.value === 'percent' && hideAmounts.value
        ? t('split.problems.sumPercent')
        : t('split.problems.sum', { total: fmt.amount(total.value, hideAmounts.value) })
    case 'amount':
      // "At least 1 pt" would tell a small bid apart while amounts are hidden.
      return hideAmounts.value ? t('split.problems.amountHidden') : t('split.problems.amount')
    default:
      return t(`split.problems.${problem.value}`)
  }
})

function share(index: number): string {
  const p = points.value[index]
  // A row's share of the bid next to its points would reveal the bid amount.
  if (hideAmounts.value || p === undefined || total.value <= 0) return '—'
  return t('split.share', { percent: fmt.pct((p / total.value) * 100) })
}

/**
 * The percentages typed so far: the progress bar while amounts are hidden. Driven by what was
 * typed, not by the points derived from it, whose rounding would hint at the bid amount.
 */
const typedPercent = computed(() =>
  rows.value.reduce((sum, r) => sum + (parsePercent(r.value) ?? 0), 0),
)
const assignedPercent = computed(() => Math.min(100, Math.max(0, typedPercent.value)))

function setMode(next: 'points' | 'percent') {
  if (next === mode.value) return
  if (!modes.value.includes(next)) return
  // Carry the current values over so switching does not lose work. A complete split stays
  // complete: percentages are distributed so they add up to exactly 100.
  const values = next === 'percent' ? toPercents(points.value, total.value) : points.value
  rows.value = rows.value.map((r, i) => {
    const value = values[i]
    return { ...r, value: value === undefined ? '' : String(value) }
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
  if (!props.bid || unavailable.value || problem.value) return
  const parts = rows.value.map((r, i) => ({ lotId: r.lotId, amount: points.value[i] ?? 0 }))
  if (await run('queue.split', { bidId: props.bid.id, parts })) open.value = false
}

const modeOptions = computed(() => [
  {
    value: 'points' as const,
    label: t('split.modePoints'),
    disabled: !modes.value.includes('points'),
  },
  {
    value: 'percent' as const,
    label: t('split.modePercent'),
    disabled: !modes.value.includes('percent'),
  },
])

const sourceText = computed(() => sourceLabel(props.bid?.source ?? '', t))
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('split.title')"
    :close-label="t('split.close')"
    :initial-focus="inlineForms ? `.split__row :is(select, button, input)` : undefined"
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

      <p v-if="unavailable" class="split__unavailable" data-test="split-unavailable">
        {{ t('split.unavailable') }}
      </p>
      <template v-else>
        <div v-if="suggestion.length" class="split__suggestion" data-test="split-suggestion">
          <span class="split__suggestion-label">{{ t('split.parsed') }}</span>
          <span v-for="(s, i) in suggestion" :key="i" class="split__chip a-num">
            {{
              s.lotId
                ? (lots.find((l) => l.id === s.lotId)?.name ?? s.target)
                : t('split.unknownLot', { name: s.target })
            }}
            ·
            <span :class="{ 'a-hidden-amount': hideAmounts }">{{
              fmt.amount(s.amount, hideAmounts)
            }}</span>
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
              class="split__remove"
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
          :value="hideAmounts ? assignedPercent : Math.max(0, Math.min(total, assigned))"
          :max="hideAmounts ? 100 : Math.max(1, total)"
          :value-text="
            hideAmounts ? t('split.share', { percent: fmt.pct(assignedPercent) }) : undefined
          "
          :label="t('split.remaining')"
          :tone="(hideAmounts ? typedPercent > 100 : left < 0) ? 'danger' : 'accent'"
          size="sm"
        />
      </template>
    </div>

    <template v-if="bid" #footer>
      <div class="split__footer">
        <p
          v-if="!unavailable"
          :id="whyId"
          class="split__why"
          :class="{ 'split__why--ok': !problem }"
          aria-live="polite"
          data-test="split-why"
        >
          {{ why }}
        </p>
        <AButtonRow stack align="end">
          <AButton variant="ghost" :disabled="busy" @click="open = false">{{
            t('split.cancel')
          }}</AButton>
          <AButton
            v-if="!unavailable"
            :disabled="Boolean(problem)"
            :loading="busy"
            :aria-describedby="whyId"
            data-test="split-apply"
            @click="apply"
          >
            {{ t('split.apply') }}
          </AButton>
        </AButtonRow>
      </div>
    </template>
  </AModal>
</template>

<style scoped>
.split {
  /* The rows wrap by the dialog's own width, not the viewport's: a bottom sheet on a phone. */
  container: split / inline-size;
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

.split__unavailable {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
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
  font-weight: var(--font-weight-medium);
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
  font-weight: var(--font-weight-medium);
}

.split__chip {
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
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
  font-weight: var(--font-weight-medium);
}

.split__rows {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  max-height: 320px;
  margin: 0;
  padding: 0;
  position: relative;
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
  font-weight: var(--font-weight-medium);
}

.split__remaining-value {
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
}

.split__footer {
  display: flex;
  flex: 1 1 100%;
  flex-direction: column;
  gap: var(--space-2);
}

.split__why {
  color: var(--color-warning);
  font-size: var(--font-size-md);
}

.split__why--ok {
  color: var(--color-success);
}

/*
 * Narrow (the phone's bottom sheet, m4-design §8): the lot gets a full-width line of its own so
 * its name stays readable; amount, share and remove follow on the next line.
 */
@container split (max-width: 479px) {
  .split__rows {
    gap: var(--space-3);
    /* The sheet scrolls already: no second scroll area inside it. */
    max-height: none;
    overflow-y: visible;
  }

  .split__row {
    flex-wrap: wrap;
    padding-bottom: var(--space-3);
    border-bottom: var(--border-width) solid var(--color-border);
  }

  .split__row-lot {
    flex: 1 1 100%;
  }

  .split__row-value {
    flex: 1 1 0;
    /* Without it the native input's intrinsic width (about 170 px) sets the column's minimum. */
    min-width: 0;
  }
}
</style>
