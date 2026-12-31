<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AIconButton, AInput, AModal, ASwitch, ATextarea, useToast } from '@/shared/ui'
import { MaxBidAmount, MaxWheelItems, type WheelItem } from '@/shared/api/contract'
import { parseAmount } from '@/shared/lib/amount'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { useSettingsStore } from '@/features/settings/store'
import { useAuctionStore } from '@/features/auction/store'
import { useCommand } from '@/features/auction/useCommand'
import { useOwnWheelStore } from '../store'
import {
  cleanWheelName,
  decodeImportFile,
  MaxWheelImportBytes,
  parseWheelFile,
  parseWheelText,
  validWheelAmount,
  type WheelImportResult,
} from '../importList'

/**
 * The own wheel list (M2-04): edit names and amounts, paste `name,amount` lines, import a
 * `.txt`/`.csv` file, copy the auction's lots, clear, and add the list to the auction as lots.
 * Every change saves itself after a pause (the store). Read-only while the list is spinning:
 * the result belongs to the list as it was spun.
 */
const props = defineProps<{
  locked?: boolean
  /** Why it is locked; the list spinning, unless given. */
  lockedReason?: string
}>()

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const wheel = useOwnWheelStore()
const auction = useAuctionStore()
const addCommand = useCommand()
const settings = useSettingsStore()

/**
 * Hide amounts covers the own list too: amounts copied from a blind auction would reveal its
 * standings. "Show amounts" unmasks them in this editor only, for editing; it is off whenever
 * the page is opened again.
 */
const showAmounts = ref(false)
const masked = computed(() => settings.effectiveHideAmounts && !showAmounts.value)

const items = computed(() => wheel.items)
const room = computed(() => Math.max(0, MaxWheelItems - items.value.length))

// ── stable row keys ──
// Items are plain {name, amount} objects. Each gets a client-side id by identity; an edited
// item takes over the id of the one it replaces, and the store keeps equal items' identity
// across saves, so rows are never remounted while someone types in them.
const ids = new WeakMap<WheelItem, string>()
let nextId = 0
function keyOf(item: WheelItem): string {
  let id = ids.get(item)
  if (!id) {
    id = `r${(nextId += 1)}`
    ids.set(item, id)
  }
  return id
}

/** Rows rendered at once (the list holds up to 2,000); "Show more" adds a page. */
const pageSize = 200
const shownCount = ref(pageSize)
const shownItems = computed(() => items.value.slice(0, shownCount.value))
const table = ref<HTMLElement>()

// ── row edits ──
function update(index: number, change: Partial<WheelItem>) {
  const next = [...items.value]
  const current = next[index]
  if (!current) return
  const replaced = { ...current, ...change }
  ids.set(replaced, keyOf(current))
  next[index] = replaced
  wheel.setItems(next)
}

function renameAt(index: number, event: Event) {
  const input = event.target as HTMLInputElement
  const current = items.value[index]
  if (!current) return
  if (props.locked) {
    input.value = current.name
    return
  }
  const name = cleanWheelName(input.value)
  if (!name) {
    input.value = current.name
    toast.show({ message: t('ownList.addInvalid', { max: fmt.num(MaxBidAmount) }), tone: 'danger' })
    return
  }
  input.value = name
  if (name !== current.name) update(index, { name })
}

function setAmountAt(index: number, event: Event) {
  const input = event.target as HTMLInputElement
  const current = items.value[index]
  if (!current) return
  const amount = parseAmount(input.value)
  if (props.locked || !validWheelAmount(amount)) {
    input.value = String(current.amount)
    if (!props.locked)
      toast.show({
        message: t('ownList.addInvalid', { max: fmt.num(MaxBidAmount) }),
        tone: 'danger',
      })
    return
  }
  input.value = String(amount)
  if (amount !== current.amount) update(index, { amount })
}

async function removeAt(index: number) {
  if (props.locked) return
  wheel.setItems(items.value.filter((_, i) => i !== index))
  // Focus stays in the table: the row that took this place (or the new last row), else the
  // add form.
  await nextTick()
  const buttons = table.value?.querySelectorAll<HTMLElement>('[data-test="own-remove"]') ?? []
  const target = buttons[Math.min(index, buttons.length - 1)]
  if (target) target.focus()
  else nameInput.value?.focus()
}

// ── add one ──
const newName = ref('')
const newAmount = ref('1')
const addError = ref('')
const nameInput = ref<InstanceType<typeof AInput>>()

function addOne() {
  if (props.locked) return
  const name = cleanWheelName(newName.value)
  const amount = newAmount.value.trim() === '' ? 1 : parseAmount(newAmount.value)
  if (room.value === 0) {
    // Enter in the fields submits even though the button is soft-disabled: say why.
    addError.value = t('ownList.full', { max: fmt.num(MaxWheelItems) })
    return
  }
  if (!name || !validWheelAmount(amount)) {
    addError.value = t('ownList.addInvalid', { max: fmt.num(MaxBidAmount) })
    return
  }
  addError.value = ''
  wheel.setItems([...items.value, { name, amount }])
  newName.value = ''
  newAmount.value = '1'
  nameInput.value?.focus()
}

// ── paste and file ──
const pasted = ref('')
const importResult = ref<WheelImportResult | null>(null)
const fileError = ref('')
const fileNote = ref('')
/** The limit is in bytes of UTF-8; only a text near it needs encoding to tell. */
const pasteTooBig = computed(() => {
  const text = pasted.value
  if (text.length > MaxWheelImportBytes) return true
  if (text.length * 3 <= MaxWheelImportBytes) return false
  return new TextEncoder().encode(text).length > MaxWheelImportBytes
})

function append(result: WheelImportResult) {
  importResult.value = result
  if (result.items.length === 0) {
    if (result.issues.length === 0 && result.overflow === 0)
      toast.show({ message: t('ownList.nothingImported') })
    return
  }
  wheel.setItems([...items.value, ...result.items])
  toast.show({
    message: t('ownList.imported', { items: fmt.count('items', result.items.length) }),
    tone: 'success',
  })
}

function addPasted() {
  if (props.locked || pasteTooBig.value || !pasted.value.trim()) return
  append(parseWheelText(pasted.value, room.value))
  if (importResult.value && importResult.value.issues.length === 0) pasted.value = ''
}

async function readFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  fileError.value = ''
  fileNote.value = ''
  if (!file || props.locked) {
    input.value = ''
    return
  }
  try {
    if (file.size > MaxWheelImportBytes) {
      fileError.value = t('ownList.fileTooBig', { size: fmt.num(MaxWheelImportBytes / 1024) })
      return
    }
    const bytes = await file.arrayBuffer()
    // A spin may have started while the file was read (M3 review L19).
    if (props.locked) return
    const decoded = decodeImportFile(bytes)
    if (decoded.encoding !== 'utf-8') fileNote.value = t('ownList.fileEncoding')
    append(parseWheelFile(file.name, decoded.text, room.value))
  } catch {
    fileError.value = t('ownList.readFailed')
  } finally {
    input.value = ''
  }
}

const shownIssues = computed(() => importResult.value?.issues.slice(0, 5) ?? [])
const moreIssues = computed(() => Math.max(0, (importResult.value?.issues.length ?? 0) - 5))

// ── copy, clear, add to auction ──
type Ask = 'copy' | 'clear' | 'add'
const asking = ref<Ask | null>(null)
const askOpen = computed({
  get: () => asking.value !== null,
  set: (value: boolean) => {
    if (!value) asking.value = null
  },
})

const lotsWithPoints = computed(() => auction.orderedLots.filter((lot) => lot.effective > 0))
const auctionItems = computed<WheelItem[]>(() =>
  lotsWithPoints.value
    .slice(0, MaxWheelItems)
    .map((lot) => ({ name: lot.name, amount: Math.min(lot.effective, MaxBidAmount) })),
)
/** Lots that do not fit the list (beyond 2,000) and amounts cut to 10⁹ by the copy. */
const copyTruncated = computed(() => Math.max(0, lotsWithPoints.value.length - MaxWheelItems))
const copyClamped = computed(
  () =>
    lotsWithPoints.value.slice(0, MaxWheelItems).filter((l) => l.effective > MaxBidAmount).length,
)
const canUseAuction = computed(() => auction.isLive)

function copyFromAuction() {
  if (props.locked) return
  if (auctionItems.value.length === 0) {
    toast.show({ message: t('ownList.nothingToCopy') })
    return
  }
  // With amounts hidden, always ask: the dialog says the copied amounts stay masked.
  if (
    items.value.length > 0 ||
    copyTruncated.value > 0 ||
    copyClamped.value > 0 ||
    settings.effectiveHideAmounts
  )
    asking.value = 'copy'
  else doCopy()
}

// The confirm dialogs below may have been open when a spin started (another tab): the list is
// read-only now (M3 review L19).
function doCopy() {
  if (props.locked) {
    asking.value = null
    return
  }
  const copied = auctionItems.value
  wheel.setItems(copied)
  asking.value = null
  toast.show({
    message: t('ownList.copied', { lots: fmt.count('lots', copied.length) }),
    tone: 'success',
  })
}

function doClear() {
  if (props.locked) {
    asking.value = null
    return
  }
  wheel.setItems([])
  asking.value = null
}

const limits = computed(() => auction.live?.limits)
const lotsAfter = computed(() => auction.lotCount + items.value.length)
const bidsAfter = computed(() => auction.bidCount + items.value.length)
const overLots = computed(() => !!limits.value && lotsAfter.value > limits.value.maxLots)
const overBids = computed(() => !!limits.value && bidsAfter.value > limits.value.maxBids)

async function doAdd() {
  if (overLots.value || overBids.value) return
  const lots = items.value.map((item) => ({ name: item.name, amount: item.amount }))
  const result = await addCommand.run('lots.replace', {
    mode: 'append',
    reason: 'import',
    sourceName: 'wheel',
    lots,
  })
  if (!result) return
  asking.value = null
  toast.show({
    message: t('ownList.added', { lots: fmt.count('lots', lots.length) }),
    tone: 'success',
  })
}

const status = computed(() => {
  if (wheel.saving) return t('ownList.saving')
  if (wheel.dirty) return t('ownList.unsaved')
  return t('ownList.saved')
})
</script>

<template>
  <section class="own" aria-labelledby="own-list-title" data-test="own-list">
    <header class="own__head">
      <div>
        <h2 id="own-list-title" class="own__title">{{ t('ownList.title') }}</h2>
        <p class="own__lead">{{ t('ownList.lead') }}</p>
      </div>
      <p class="own__status" role="status" data-test="own-status">
        {{ status }}
        <span v-if="wheel.expiresAt && !wheel.dirty" class="own__expires">
          · {{ t('ownList.expires', { date: fmt.date(wheel.expiresAt) }) }}
        </span>
      </p>
    </header>
    <p v-if="locked" class="own__locked" role="status" data-test="own-locked">
      {{ lockedReason ?? t('ownList.lockedSpinning') }}
    </p>

    <form class="own__add" data-test="own-add" @submit.prevent="addOne">
      <AInput
        ref="nameInput"
        v-model="newName"
        :label="t('ownList.addName')"
        size="sm"
        maxlength="200"
        class="own__add-name"
      />
      <AInput
        v-model="newAmount"
        :label="t('ownList.addAmount')"
        size="sm"
        numeric
        inputmode="numeric"
        class="own__add-amount"
      />
      <AButton
        type="submit"
        size="sm"
        icon-start="plus"
        :soft-disabled="locked"
        :aria-describedby="addError ? 'own-add-error' : room === 0 ? 'own-full' : undefined"
      >
        {{ t('ownList.add') }}
      </AButton>
      <!-- One message: the hint, replaced by the alert when Enter is pressed on a full list. -->
      <p v-if="room === 0 && !addError" id="own-full" class="own__hint" data-test="own-full">
        {{ t('ownList.full', { max: fmt.num(MaxWheelItems) }) }}
      </p>
      <p
        v-if="addError"
        id="own-add-error"
        class="own__error"
        role="alert"
        data-test="own-add-error"
      >
        {{ addError }}
      </p>
    </form>

    <p v-if="items.length === 0" class="own__empty">{{ t('ownList.empty') }}</p>
    <div v-else ref="table" class="own__table-wrap">
      <table class="own__table" data-test="own-table">
        <caption class="a-visually-hidden">
          {{
            t('ownList.tableCaption')
          }}
        </caption>
        <thead>
          <tr>
            <th scope="col">{{ t('ownList.colName') }}</th>
            <th scope="col" class="own__num">{{ t('ownList.colAmount') }}</th>
            <th scope="col">
              <span class="a-visually-hidden">{{ t('ownList.colActions') }}</span>
            </th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(item, index) in shownItems" :key="keyOf(item)" class="own__row">
            <td>
              <input
                class="own__cell"
                :value="item.name"
                maxlength="200"
                :readonly="locked"
                :aria-label="t('ownList.nameLabel', { n: index + 1 })"
                @change="renameAt(index, $event)"
              />
            </td>
            <td class="own__num">
              <span
                v-if="masked"
                class="own__cell own__cell--num own__cell--masked a-num a-hidden-amount"
                :aria-label="t('ownList.amountHiddenLabel', { n: index + 1 })"
                data-test="own-amount-masked"
                >{{ maskedAmount }}</span
              >
              <input
                v-else
                class="own__cell own__cell--num a-num"
                :value="item.amount"
                inputmode="numeric"
                :readonly="locked"
                :aria-label="t('ownList.amountLabel', { n: index + 1 })"
                @change="setAmountAt(index, $event)"
              />
            </td>
            <td class="own__actions-cell">
              <AIconButton
                icon="trash"
                size="sm"
                variant="ghost"
                :label="t('ownList.remove', { name: item.name })"
                :soft-disabled="locked"
                data-test="own-remove"
                @click="removeAt(index)"
              />
            </td>
          </tr>
        </tbody>
      </table>
      <AButton
        v-if="items.length > shownCount"
        size="sm"
        variant="ghost"
        class="own__more"
        data-test="own-more"
        @click="shownCount += pageSize"
      >
        {{
          t('ownList.showMore', {
            shown: fmt.num(shownCount),
            total: fmt.num(items.length),
          })
        }}
      </AButton>
    </div>
    <p class="own__total a-num" data-test="own-total">
      {{
        t('ownList.total', {
          items: fmt.count('items', items.length),
          total: fmt.amount(wheel.total, masked),
        })
      }}
    </p>
    <ASwitch
      v-if="settings.effectiveHideAmounts"
      v-model="showAmounts"
      :label="t('ownList.showAmounts')"
      :description="t('ownList.showAmountsHint')"
      data-test="own-show-amounts"
    />

    <details class="own__import">
      <summary>{{ t('ownList.pasteTitle') }}</summary>
      <div class="own__import-body">
        <ATextarea
          v-model="pasted"
          :label="t('ownList.pasteLabel')"
          :placeholder="t('ownList.pastePlaceholder')"
          :rows="5"
          data-test="own-paste"
        />
        <AButton
          size="sm"
          variant="secondary"
          :soft-disabled="!pasted.trim() || pasteTooBig || locked"
          data-test="own-paste-add"
          @click="addPasted"
        >
          {{ t('ownList.pasteAdd') }}
        </AButton>
        <label class="own__file">
          <span>{{ t('ownList.fileLabel') }}</span>
          <input
            type="file"
            accept=".txt,.csv,text/plain,text/csv"
            :disabled="locked"
            data-test="own-file"
            @change="readFile"
          />
        </label>
        <p v-if="pasteTooBig" class="own__error" role="alert" data-test="own-paste-too-big">
          {{ t('ownList.pasteTooBig', { size: fmt.num(MaxWheelImportBytes / 1024) }) }}
        </p>
        <p v-if="fileError" class="own__error" role="alert">{{ fileError }}</p>
        <p v-if="fileNote" class="own__hint" role="status" data-test="own-file-note">
          {{ fileNote }}
        </p>
        <ul
          v-if="shownIssues.length || importResult?.overflow"
          class="own__issues"
          data-test="own-issues"
        >
          <li v-for="issue in shownIssues" :key="`${issue.line}-${issue.code}`">
            {{
              t(`ownList.issues.${issue.code}`, { line: issue.line, max: fmt.num(MaxBidAmount) })
            }}
          </li>
          <li v-if="moreIssues">{{ fmt.count('moreProblems', moreIssues) }}</li>
          <li v-if="importResult?.overflow">
            {{
              t(
                'ownList.overflow',
                { n: fmt.num(importResult.overflow), max: fmt.num(MaxWheelItems) },
                importResult.overflow,
              )
            }}
          </li>
        </ul>
      </div>
    </details>

    <div class="own__tools">
      <AButton
        size="sm"
        variant="secondary"
        icon-start="split"
        :soft-disabled="!canUseAuction || locked"
        data-test="own-copy"
        @click="canUseAuction && copyFromAuction()"
      >
        {{ t('ownList.copyFromAuction') }}
      </AButton>
      <AButton
        size="sm"
        variant="secondary"
        icon-start="gavel"
        :soft-disabled="!canUseAuction || items.length === 0 || locked"
        data-test="own-add-to-auction"
        @click="canUseAuction && items.length > 0 && !locked && (asking = 'add')"
      >
        {{ t('ownList.addToAuction') }}
      </AButton>
      <AButton
        size="sm"
        variant="ghost"
        icon-start="trash"
        :soft-disabled="items.length === 0 || locked"
        data-test="own-clear"
        @click="items.length > 0 && !locked && (asking = 'clear')"
      >
        {{ t('ownList.clear') }}
      </AButton>
    </div>
    <p v-if="!canUseAuction" class="own__hint">{{ t('ownList.noAuction') }}</p>

    <AModal
      v-model:open="askOpen"
      :title="
        asking === 'copy'
          ? t('ownList.copyTitle')
          : asking === 'clear'
            ? t('ownList.clearTitle')
            : t('ownList.addTitle')
      "
      :close-label="t('ownList.close')"
      :persistent="addCommand.busy.value"
      size="sm"
    >
      <div class="own__ask" data-test="own-ask">
        <template v-if="asking === 'copy'">
          <p>
            {{
              t('ownList.copyDescription', {
                items: fmt.count('items', items.length),
                lots: fmt.count('lots', auctionItems.length),
              })
            }}
          </p>
          <p v-if="settings.effectiveHideAmounts" data-test="own-copy-hidden">
            {{ t('ownList.copyHidden') }}
          </p>
          <p v-if="copyTruncated" class="own__warning" data-test="own-copy-truncated">
            {{
              t(
                'ownList.copyTruncated',
                { n: fmt.num(copyTruncated), max: fmt.num(MaxWheelItems) },
                copyTruncated,
              )
            }}
          </p>
          <p v-if="copyClamped" class="own__warning" data-test="own-copy-clamped">
            {{
              t(
                'ownList.copyClamped',
                { n: fmt.num(copyClamped), max: fmt.num(MaxBidAmount) },
                copyClamped,
              )
            }}
          </p>
        </template>
        <template v-else-if="asking === 'clear'">
          <p>{{ t('ownList.clearDescription', { items: fmt.count('items', items.length) }) }}</p>
        </template>
        <template v-else-if="asking === 'add' && limits">
          <p>
            {{
              t('ownList.addDescription', {
                items: fmt.count('items', items.length),
                name: auction.meta?.name ?? '',
              })
            }}
          </p>
          <p class="a-num">
            {{
              t('ownList.addLots', {
                count: fmt.num(auction.lotCount),
                added: fmt.num(items.length),
                max: fmt.num(limits.maxLots),
              })
            }}
          </p>
          <p class="a-num">
            {{
              t('ownList.addBids', {
                count: fmt.num(auction.bidCount),
                added: fmt.num(items.length),
                max: fmt.num(limits.maxBids),
              })
            }}
          </p>
          <p v-if="overLots" class="own__error" role="alert" data-test="own-over-lots">
            {{ t('ownList.addOverLots', { max: fmt.num(limits.maxLots) }) }}
          </p>
          <p v-if="overBids" class="own__error" role="alert">
            {{ t('ownList.addOverBids', { max: fmt.num(limits.maxBids) }) }}
          </p>
        </template>
        <div class="own__ask-actions">
          <AButton variant="ghost" :disabled="addCommand.busy.value" @click="asking = null">
            {{ t('ownList.cancel') }}
          </AButton>
          <AButton v-if="asking === 'copy'" data-test="own-ask-confirm" @click="doCopy">
            {{ t('ownList.copyConfirm') }}
          </AButton>
          <AButton
            v-else-if="asking === 'clear'"
            variant="danger"
            data-test="own-ask-confirm"
            @click="doClear"
          >
            {{ t('ownList.clearConfirm') }}
          </AButton>
          <AButton
            v-else
            :loading="addCommand.busy.value"
            :soft-disabled="overLots || overBids"
            data-test="own-ask-confirm"
            @click="doAdd"
          >
            {{ t('ownList.addConfirm', { items: fmt.count('items', items.length) }) }}
          </AButton>
        </div>
      </div>
    </AModal>
  </section>
</template>

<style scoped>
.own {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.own__head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--space-2) var(--space-4);
}

.own__title {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
}

.own__lead,
.own__status,
.own__hint,
.own__total,
.own__empty {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.own__add {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: var(--space-2);
}

.own__add-name {
  flex: 1 1 180px;
}

.own__add-amount {
  flex: 0 1 96px;
}

.own__locked,
.own__warning {
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--color-warning-soft);
  font-size: var(--font-size-md);
}

.own__more {
  width: 100%;
}

.own__error {
  flex: 1 1 100%;
  color: var(--color-danger);
  font-size: var(--font-size-md);
}

.own__table-wrap {
  max-height: 360px;
  position: relative;
  overflow-y: auto;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-control);
}

.own__table {
  width: 100%;
  border-collapse: collapse;
}

.own__table th {
  position: sticky;
  top: 0;
  z-index: var(--z-raised);
  padding: var(--space-1-5) var(--space-2);
  background: var(--color-surface-2);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  text-align: left;
}

.own__row {
  border-top: 1px solid var(--color-border);
  content-visibility: auto;
  contain-intrinsic-size: auto 40px;
}

.own__table td {
  padding: var(--space-0-5) var(--space-1);
}

.own__num {
  width: 110px;
}

.own__actions-cell {
  width: 40px;
}

.own__cell {
  width: 100%;
  height: var(--control-height-sm);
  padding: 0 var(--space-2);
  border: 1px solid transparent;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text);
  font: inherit;
  font-size: var(--font-size-md);
}

.own__cell:hover {
  border-color: var(--color-border-strong);
}

.own__cell:focus-visible {
  border-color: var(--color-border-strong);
  background: var(--color-surface-2);
}

.own__cell--num {
  text-align: right;
}

.own__cell--masked {
  display: block;
  user-select: none;
}

.own__import summary {
  padding-block: var(--space-3);
  cursor: pointer;
  font-weight: var(--font-weight-medium);
}

.own__import-body {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--space-2-5);
  padding-top: var(--space-2-5);
}

.own__import-body > :first-child {
  align-self: stretch;
}

.own__file {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
}

.own__issues {
  margin: 0;
  padding-left: var(--space-5);
  color: var(--color-danger);
  font-size: var(--font-size-md);
}

.own__tools {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.own__ask {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.own__ask-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--space-2);
}
</style>
