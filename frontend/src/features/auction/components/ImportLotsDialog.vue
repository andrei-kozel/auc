<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AButton,
  AButtonRow,
  ACheckbox,
  AFilePicker,
  AInput,
  AModal,
  ASegmented,
  ASelect,
  ATabs,
  ATextarea,
  useToast,
} from '@/shared/ui'
import { MaxBidsPerAuction, MaxSaveNameLength } from '@/shared/api/contract'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { cleanName } from '@/shared/lib/cleanName'
import { useSettingsStore } from '@/features/settings/store'
import { useAuctionStore } from '../store'
import { useCommand } from '../useCommand'
import { useInlineForms } from '../useBoardLayout'
import { usePaidRemoval, type RemovalOutcome } from '../usePaidRemoval'
import { useCapabilities } from '../useCapabilities'
import { affectedPaid } from '../paidBids'
import { saveErrorMessage } from '../commandErrors'
import { savesApi } from '../saves'
import {
  bidsNeeded,
  csvToLots,
  guessCsvColumns,
  parseCsv,
  parseLotList,
  parseLotsFile,
  MaxImportBytes,
  type ImportIssue,
  type ImportResult,
} from '../lotsFile'

/**
 * Import lots (M1-10, not in the UI design): an exported file, a pasted list or CSV with
 * column pick. The lots go into the table (`lots.replace`, reason import) or into a new save.
 */
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
/** With a mouse the first field has the focus; on a phone it would bring up the keyboard. */
const inlineForms = useInlineForms()
const fmt = useFormat()
const toast = useToast()
const store = useAuctionStore()
const command = useCommand()
const removal = usePaidRemoval(command)
const hideAmounts = computed(() => useSettingsStore().effectiveHideAmounts)

type Source = 'file' | 'list' | 'csv'
type Destination = 'append' | 'replace' | 'save'

const source = ref<Source>('file')
/** The chosen file's text (parsed against the destination's limits below). */
const fileText = ref<string | null>(null)
const fileTitle = ref('')
const fileName = ref('')
/** Names of the chosen files, shown next to their buttons. */
const picked = ref<{ file?: string; csv?: string }>({})
const list = ref('')
const csvText = ref('')
/**
 * A CSV file read while amounts are hidden: kept here instead of in the visible text box, where
 * its amounts would be readable on stream (QA BUG-B). Typing into the box replaces it.
 */
const csvFile = ref<{ name: string; text: string } | null>(null)
/** The CSV being imported: the hidden file's text, else what is in the box. */
const csvSource = computed(() => csvFile.value?.text ?? csvText.value)
watch(csvText, (text) => {
  if (text !== '') csvFile.value = null
})
const nameColumn = ref<string>('0')
const costColumn = ref<string>('none')
const header = ref(false)
const destination = ref<Destination>('append')
const saveName = ref('')
const saving = ref(false)
const readError = ref(false)
const tooBig = ref(false)

/** Cuts text to `max` characters (code points), as the server counts them. */
function truncate(text: string, max: number): string {
  const chars = [...text]
  return chars.length > max ? chars.slice(0, max).join('') : text
}

const canTouchTable = computed(() => store.phase === 'live')
const caps = useCapabilities()
/**
 * The destinations this viewer may pick (M4-03): appending needs editLots and changeAmounts,
 * replacing delete as well (and refunds with channel-point bids in the table); a save is the
 * streamer's (m4-design §3.3).
 */
const allowed = computed<Record<Destination, boolean>>(() => ({
  append: canTouchTable.value && caps.canCommand('lots.replace', { replaceMode: 'append' }),
  replace:
    canTouchTable.value &&
    (caps.canCommand('lots.replace', { replaceMode: 'replace', paid: true }) ||
      (caps.canCommand('lots.replace', { replaceMode: 'replace' }) &&
        affectedPaid(store.live, { kind: 'replace' }).count === 0)),
  save: caps.streamer(),
}))

watch(open, (isOpen) => {
  if (!isOpen) return
  source.value = 'file'
  picked.value = {}
  fileText.value = null
  fileTitle.value = ''
  fileName.value = ''
  list.value = ''
  csvText.value = ''
  csvFile.value = null
  header.value = false
  readError.value = false
  tooBig.value = false
  destination.value =
    (['append', 'replace', 'save'] as const).find((d) => allowed.value[d]) ?? 'save'
  saveName.value = ''
})

const tabs = computed(() => [
  { id: 'file' as const, label: t('importLots.tabFile') },
  { id: 'list' as const, label: t('importLots.tabList') },
  { id: 'csv' as const, label: t('importLots.tabCsv') },
])

const textTooBig = computed(
  () => list.value.length > MaxImportBytes || csvSource.value.length > MaxImportBytes,
)
const csvRows = computed(() =>
  csvSource.value.trim() && csvSource.value.length <= MaxImportBytes
    ? parseCsv(csvSource.value)
    : [],
)
const columnCount = computed(() => csvRows.value.reduce((n, row) => Math.max(n, row.length), 0))
/** A column's first cell as a hint; numbers are masked while amounts are hidden. */
function columnSample(cell: string): string {
  if (hideAmounts.value && /\d/.test(cell)) return maskedAmount
  return cell.slice(0, 24)
}

const columnOptions = computed(() =>
  Array.from({ length: columnCount.value }, (_, i) => ({
    value: String(i),
    label: t('importLots.column', { n: i + 1, sample: columnSample(csvRows.value[0]?.[i] ?? '') }),
  })),
)
const costOptions = computed(() => [
  { value: 'none', label: t('importLots.noCost') },
  ...columnOptions.value,
])

/** The user picked columns or the header flag: later edits of the text keep their choice. */
const columnsTouched = ref(false)

// Sensible defaults when a CSV arrives.
watch(csvRows, (rows) => {
  if (!rows.length) {
    columnsTouched.value = false
    return
  }
  if (columnsTouched.value) return
  const guess = guessCsvColumns(rows)
  nameColumn.value = String(guess.nameColumn)
  costColumn.value = guess.costColumn === null ? 'none' : String(guess.costColumn)
  header.value = guess.header
})

const appending = computed(() => destination.value === 'append')
/** Checked against the live auction's caps; appended lots also count what is already there. */
const importLimits = computed(() => ({
  maxBids: store.live?.limits.maxBids,
  lockedBase: appending.value
    ? store.orderedLots.reduce((sum, lot) => sum + (lot.lockedBp ?? 0), 0)
    : 0,
}))

const result = computed<ImportResult | null>(() => {
  switch (source.value) {
    case 'file':
      return fileText.value === null ? null : parseLotsFile(fileText.value, importLimits.value)
    case 'list':
      return list.value.trim() && list.value.length <= MaxImportBytes
        ? parseLotList(list.value, importLimits.value)
        : null
    case 'csv':
      if (!csvRows.value.length) return null
      return csvToLots(csvRows.value, {
        nameColumn: Number(nameColumn.value),
        costColumn: costColumn.value === 'none' ? null : Number(costColumn.value),
        header: header.value,
        ...importLimits.value,
      })
  }
  return null
})

const lots = computed(() => result.value?.lots ?? [])
const total = computed(() => lots.value.reduce((s, lot) => s + lot.amount, 0))
const maxLots = computed(() => store.live?.limits.maxLots ?? 2000)
const maxBids = computed(() => store.live?.limits.maxBids ?? MaxBidsPerAuction)
const lotsAfter = computed(() => lots.value.length + (appending.value ? store.lotCount : 0))
const bidsAfter = computed(() => bidsNeeded(lots.value) + (appending.value ? store.bidCount : 0))
const tooMany = computed(() => lotsAfter.value > maxLots.value)
const tooManyBids = computed(() => bidsAfter.value > maxBids.value)
const shownIssues = computed(() => (result.value?.issues ?? []).slice(0, 5))
const moreIssues = computed(() => Math.max(0, (result.value?.issues.length ?? 0) - 5))
const canImport = computed(
  () =>
    lots.value.length > 0 &&
    !tooMany.value &&
    !tooManyBids.value &&
    (destination.value !== 'save' || saveName.value.trim() !== '') &&
    allowed.value[destination.value],
)

function issueText(issue: ImportIssue): string {
  return t(`importLots.issues.${issue.code}`, { line: issue.line ?? 0 })
}

async function readFile(event: Event, kind: 'file' | 'csv') {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  readError.value = false
  tooBig.value = false
  if (!file) return
  if (file.size > MaxImportBytes) {
    tooBig.value = true
    input.value = ''
    return
  }
  picked.value = { ...picked.value, [kind]: file.name }
  try {
    const text = await file.text()
    if (kind === 'file') {
      fileText.value = text
      fileName.value = cleanName(file.name, Infinity) ?? ''
      fileTitle.value = parseLotsFile(text).name ?? ''
      if (fileTitle.value && !saveName.value)
        saveName.value = truncate(fileTitle.value, MaxSaveNameLength)
    } else {
      columnsTouched.value = false
      if (hideAmounts.value) {
        csvText.value = ''
        csvFile.value = { name: file.name, text }
      } else {
        csvFile.value = null
        csvText.value = text
      }
    }
  } catch {
    readError.value = true
  }
}

// A moderator never gets "save" (hidden); append or replace only lack the state or the grant now.
const destinationOptions = computed(() => [
  { value: 'append' as const, label: t('importLots.toAppend'), disabled: !allowed.value.append },
  { value: 'replace' as const, label: t('importLots.toReplace'), disabled: !allowed.value.replace },
  ...(allowed.value.save ? [{ value: 'save' as const, label: t('importLots.toSave') }] : []),
])

async function runImport() {
  if (!canImport.value) return
  const count = lots.value.length
  if (destination.value === 'save') {
    saving.value = true
    try {
      const name = truncate(saveName.value.trim(), MaxSaveNameLength)
      await savesApi.create({ name, lots: lots.value })
      toast.show({
        message: t('importLots.savedAs', { lots: fmt.count('lots', count), name }),
        tone: 'success',
      })
      open.value = false
    } catch (error) {
      toast.show({
        message: saveErrorMessage(error, t, store.live?.limits, fmt.num),
        tone: 'danger',
      })
    } finally {
      saving.value = false
    }
    return
  }
  const sourceName =
    truncate(source.value === 'file' ? fileTitle.value || fileName.value : '', MaxSaveNameLength) ||
    undefined
  const payload = {
    mode: destination.value,
    reason: 'import' as const,
    lots: lots.value,
    ...(sourceName ? { sourceName } : {}),
  }
  // Replacing the table takes its channel-point bids out: the paid-bids dialog asks first.
  const outcome: RemovalOutcome =
    payload.mode === 'replace'
      ? await removal.remove('lots.replace', payload, { kind: 'replace' }, { announce: false })
      : await command
          .run('lots.replace', payload)
          .then((result) =>
            result ? { status: 'done' as const, result, count: 0 } : { status: 'failed' as const },
          )
  if (outcome.status === 'done') {
    const imported = t('importLots.imported', { lots: fmt.count('lots', count) })
    toast.show({
      message: [imported, outcome.paidText].filter(Boolean).join(' '),
      tone: 'success',
      ...outcome.toastAction,
    })
    open.value = false
  }
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('importLots.title')"
    :description="t('importLots.description')"
    :close-label="t('importLots.close')"
    :initial-focus="
      inlineForms
        ? `[role='tabpanel']:not([style*='none']) :is(.a-file-picker__button, textarea)`
        : undefined
    "
    size="lg"
    icon="plus"
    :persistent="saving || command.busy.value"
  >
    <div class="import">
      <ATabs v-model="source" :tabs="tabs" :label="t('importLots.tabsLabel')">
        <template #file>
          <AFilePicker
            class="import__file"
            :label="t('importLots.fileLabel')"
            :button="t('importLots.chooseFile')"
            :file-name="picked.file"
            accept=".json,application/json"
            data-test="import-file"
            @change="readFile($event, 'file')"
          />
        </template>
        <template #list>
          <ATextarea
            v-model="list"
            :label="t('importLots.listLabel')"
            :placeholder="t('importLots.listPlaceholder')"
            :rows="8"
            data-test="import-list"
          />
        </template>
        <template #csv>
          <div class="import__csv">
            <AFilePicker
              class="import__file"
              :label="t('importLots.csvLabel')"
              :button="t('importLots.chooseFile')"
              :file-name="picked.csv"
              accept=".csv,text/csv,text/plain"
              data-test="import-csv-file"
              @change="readFile($event, 'csv')"
            />
            <ATextarea
              v-model="csvText"
              :label="t('importLots.csvPaste')"
              :rows="5"
              data-test="import-csv"
            />
            <p v-if="csvFile" class="import__muted" role="status" data-test="import-csv-loaded">
              {{
                t('importLots.csvFileLoaded', {
                  name: csvFile.name,
                  rows: fmt.count('rows', csvRows.length),
                })
              }}
            </p>
            <div v-if="columnCount > 0" class="import__columns">
              <ASelect
                v-model="nameColumn"
                @update:model-value="columnsTouched = true"
                :label="t('importLots.nameColumn')"
                :options="columnOptions"
                size="sm"
                data-test="import-name-column"
              />
              <ASelect
                v-model="costColumn"
                @update:model-value="columnsTouched = true"
                :label="t('importLots.costColumn')"
                :options="costOptions"
                size="sm"
                data-test="import-cost-column"
              />
              <ACheckbox
                v-model="header"
                @update:model-value="columnsTouched = true"
                :label="t('importLots.header')"
                data-test="import-header"
              />
            </div>
          </div>
        </template>
      </ATabs>

      <p v-if="readError" class="import__issue" role="alert">{{ t('importLots.readError') }}</p>
      <p v-if="tooBig || textTooBig" class="import__issue" role="alert" data-test="import-too-big">
        {{ t('importLots.issues.tooBig') }}
      </p>

      <section
        v-if="result"
        class="import__preview"
        :aria-label="t('importLots.preview')"
        data-test="import-preview"
      >
        <p class="import__summary a-num">
          {{
            t('importLots.previewSummary', {
              lots: fmt.count('lots', lots.length),
              total: fmt.amount(total, hideAmounts),
            })
          }}
        </p>
        <ol v-if="lots.length" class="import__lots">
          <li v-for="(lot, i) in lots.slice(0, 8)" :key="i" class="import__lot">
            <span class="import__lot-name">{{ lot.name }}</span>
            <span class="a-num" :class="{ 'a-hidden-amount': hideAmounts }">{{
              fmt.amount(lot.amount, hideAmounts)
            }}</span>
          </li>
        </ol>
        <p v-if="lots.length > 8" class="import__muted">
          {{ t('importLots.previewMore', { count: lots.length - 8 }) }}
        </p>
        <ul v-if="shownIssues.length" class="import__issues" data-test="import-issues">
          <li
            v-for="(issue, i) in shownIssues"
            :key="i"
            class="import__issue"
            :class="{ 'import__issue--warning': issue.warning }"
          >
            {{ issueText(issue) }}
          </li>
          <li v-if="moreIssues" class="import__issue">
            {{ fmt.count('moreProblems', moreIssues) }}
          </li>
        </ul>
        <p v-if="tooMany" class="import__issue" role="alert" data-test="import-too-many">
          {{ t('importLots.tooMany', { max: fmt.num(maxLots), count: fmt.num(lotsAfter) }) }}
        </p>
        <p v-if="tooManyBids" class="import__issue" role="alert" data-test="import-too-many-bids">
          {{ t('importLots.tooManyBids', { max: fmt.num(maxBids), count: fmt.num(bidsAfter) }) }}
        </p>
      </section>

      <div class="import__destination">
        <p class="import__label" aria-hidden="true">{{ t('importLots.destination') }}</p>
        <ASegmented
          v-model="destination"
          :options="destinationOptions"
          :label="t('importLots.destination')"
          size="sm"
          :stack="300"
          class="import__where"
        />
        <div v-if="destination === 'save'" class="import__save-name">
          <AInput
            v-model="saveName"
            :label="t('importLots.saveName')"
            :maxlength="MaxSaveNameLength"
            size="sm"
            data-test="import-save-name"
          />
        </div>
      </div>
    </div>

    <template #footer>
      <AButtonRow stack align="end">
        <AButton
          variant="ghost"
          :disabled="saving || command.busy.value"
          data-test="import-cancel"
          @click="open = false"
          >{{ t('tableTools.cancel') }}</AButton
        >
        <AButton
          :disabled="!canImport"
          :loading="saving || command.busy.value"
          data-test="import-submit"
          @click="runImport"
        >
          {{ t('importLots.import', { lots: fmt.count('lots', lots.length) }) }}
        </AButton>
      </AButtonRow>
    </template>
  </AModal>
</template>

<style scoped>
.import {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.import__file {
  padding-top: var(--space-3);
}

.import__csv {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.import__columns {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: var(--space-3);
}

.import__preview {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  border-radius: var(--radius-md);
  background: var(--color-surface-2);
}

.import__summary {
  font-weight: var(--font-weight-medium);
}

.import__lots,
.import__issues {
  margin: 0;
  padding: 0;
  list-style: none;
}

.import__lot {
  display: flex;
  justify-content: space-between;
  gap: var(--space-3);
  font-size: var(--font-size-md);
}

.import__lot-name {
  min-width: 0;
  overflow-wrap: anywhere;
}

.import__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.import__issue {
  color: var(--color-danger);
  font-size: var(--font-size-md);
}

.import__issue--warning {
  color: var(--color-warning);
}

.import__destination {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: var(--space-3);
}

.import__label {
  flex: 1 1 100%;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
}

/* A width of its own: worked out from its names it came out under the 300 px where it stacks. */
.import__where {
  flex: 0 1 480px;
}

@media (max-width: 640px) {
  .import__where {
    flex: 1 1 100%;
  }
}

.import__save-name {
  flex: 1 1 220px;
}
</style>
