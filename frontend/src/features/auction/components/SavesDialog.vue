<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABadge,
  ABanner,
  AButton,
  AButtonRow,
  AInput,
  AMenu,
  AModal,
  ASkeleton,
  useToast,
  type MenuItem,
} from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import {
  CodeInvalid,
  CodeSaveNameTaken,
  MaxSaveNameLength,
  SaveKindAutosave,
  SaveKindNamed,
  SaveKindSafety,
  type SaveSummary,
} from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useSettingsStore } from '@/features/settings/store'
import { useAuctionStore } from '../store'
import { useCommand } from '../useCommand'
import { useInlineForms } from '../useBoardLayout'
import { usePaidRemoval } from '../usePaidRemoval'
import { saveErrorMessage } from '../commandErrors'
import { savesApi } from '../saves'
import { downloadText, lotsFileName, toLotsFile } from '../lotsFile'

/**
 * Saves (M1-10, not in the UI design): named saves, the autosave and the safety copy. Save the
 * current table, overwrite, load (replace or append, as one undoable `lots.replace`), delete
 * and export.
 */
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
/** With a mouse the first field has the focus; on a phone it would bring up the keyboard. */
const inlineForms = useInlineForms()
const fmt = useFormat()
const toast = useToast()
const store = useAuctionStore()
const load = useCommand()
const removal = usePaidRemoval(load)
/** Blind auction: totals of saves (the autosave holds the live table) are masked too. */
const hideAmounts = computed(() => useSettingsStore().effectiveHideAmounts)

const saves = shallowRef<SaveSummary[]>([])
const status = ref<'loading' | 'ready' | 'error'>('loading')
const name = ref('')
const tried = ref(false)
const busy = ref<string | null>(null)
const taken = shallowRef<SaveSummary | null>(null)
const expanded = ref<string | null>(null)
const confirmDelete = ref<string | null>(null)

const auctionId = computed(() => store.current?.id)
const canWrite = computed(() => store.phase === 'live' && store.lotCount > 0)
const canLoad = computed(() => store.phase === 'live')
const nameError = computed(() => {
  if (!tried.value) return undefined
  if (!name.value.trim()) return t('saves.nameRequired')
  if (taken.value) return t('saves.nameTaken')
  return undefined
})

function fail(error: unknown) {
  toast.show({ message: saveErrorMessage(error, t, store.live?.limits, fmt.num), tone: 'danger' })
}

async function refresh() {
  status.value = 'loading'
  try {
    saves.value = await savesApi.list()
    status.value = 'ready'
  } catch {
    status.value = 'error'
  }
}

watch(open, (isOpen) => {
  if (!isOpen) return
  name.value = store.live?.meta.name ?? ''
  tried.value = false
  taken.value = null
  expanded.value = null
  confirmDelete.value = null
  void refresh()
})

function kindLabel(kind: string) {
  if (kind === SaveKindAutosave) return t('saves.kindAutosave')
  if (kind === SaveKindSafety) return t('saves.kindSafety')
  return t('saves.kindNamed')
}

function kindHint(kind: string) {
  if (kind === SaveKindAutosave) return t('saves.autosaveHint')
  if (kind === SaveKindSafety) return t('saves.safetyHint')
  return undefined
}

async function saveCurrent() {
  tried.value = true
  taken.value = null
  const trimmed = name.value.trim()
  if (!trimmed || !auctionId.value) return
  busy.value = 'create'
  try {
    await savesApi.create({ name: trimmed, fromAuctionId: auctionId.value })
    toast.show({ message: t('saves.saved', { name: trimmed }), tone: 'success' })
    tried.value = false
    await refresh()
  } catch (error) {
    if (!isApiError(error, CodeSaveNameTaken)) {
      fail(error)
      return
    }
    const named = () =>
      saves.value.find(
        (s) =>
          s.kind === SaveKindNamed && s.name.toLocaleLowerCase() === trimmed.toLocaleLowerCase(),
      ) ?? null
    // Saved in another tab since the list was loaded: refresh it to offer the overwrite.
    if (!named()) await refresh()
    taken.value = named()
    if (!taken.value) fail(error)
  } finally {
    busy.value = null
  }
}

async function overwrite(save: SaveSummary) {
  if (!auctionId.value) return
  busy.value = save.id
  try {
    await savesApi.overwrite(save.id, { name: save.name, fromAuctionId: auctionId.value })
    toast.show({ message: t('saves.overwritten', { name: save.name }), tone: 'success' })
    taken.value = null
    tried.value = false
    await refresh()
  } catch (error) {
    fail(error)
  } finally {
    busy.value = null
  }
}

/** Behind a save's "⋯": what is not loading it. */
function menuOf(save: SaveSummary): MenuItem[] {
  const own = save.kind === SaveKindNamed
  return [
    { id: 'export', label: t('saves.exportOne'), icon: 'external-link', test: 'save-export' },
    ...(own
      ? [
          {
            id: 'overwrite',
            label: t('saves.overwrite'),
            icon: 'refresh' as const,
            disabled: !canWrite.value,
            test: 'save-overwrite',
          },
          {
            id: 'delete',
            label: t('saves.delete'),
            icon: 'trash' as const,
            danger: true,
            test: 'save-delete',
          },
        ]
      : []),
  ]
}

function act(save: SaveSummary, id: string) {
  if (id === 'export') void exportSave(save)
  else if (id === 'overwrite') void overwrite(save)
  else confirmDelete.value = save.id
}

async function remove(save: SaveSummary) {
  busy.value = save.id
  try {
    await savesApi.remove(save.id)
    toast.show({ message: t('saves.deleted', { name: save.name }), tone: 'success' })
    confirmDelete.value = null
    await refresh()
  } catch (error) {
    fail(error)
  } finally {
    busy.value = null
  }
}

/**
 * Added to the table, this save's locked shares would reach 100 %. The server refuses that with
 * the general code `invalid` only, so what is wrong is worked out here.
 */
function locksFull(lots: readonly { lockedBp?: number }[]): boolean {
  const locked = (sum: number, lot: { lockedBp?: number }) => sum + (lot.lockedBp ?? 0)
  return lots.reduce(locked, store.orderedLots.reduce(locked, 0)) >= 10_000
}

async function loadSave(save: SaveSummary, mode: 'replace' | 'append') {
  busy.value = save.id
  try {
    const full = await savesApi.get(save.id)
    const payload = {
      mode,
      reason: 'load' as const,
      sourceName: save.name,
      lots: full.lots ?? [],
    }
    // Replacing the table takes its channel-point bids out: the paid-bids dialog asks first.
    const outcome =
      mode === 'replace'
        ? await removal.remove('lots.replace', payload, { kind: 'replace' }, { announce: false })
        : await load
            .run('lots.replace', payload, {
              errors: locksFull(payload.lots) ? { [CodeInvalid]: t('saves.locksFull') } : {},
            })
            .then((result) =>
              result
                ? ({ status: 'done', result, count: 0 } as const)
                : ({ status: 'failed' } as const),
            )
    if (outcome.status === 'done') {
      const loaded = t('saves.loaded', { name: save.name })
      const paidText = 'paidText' in outcome ? outcome.paidText : undefined
      const action = 'toastAction' in outcome ? outcome.toastAction : undefined
      toast.show({
        message: [loaded, paidText].filter(Boolean).join(' '),
        tone: 'success',
        ...action,
      })
      open.value = false
    }
  } catch (error) {
    fail(error)
  } finally {
    busy.value = null
  }
}

async function exportSave(save: SaveSummary) {
  busy.value = save.id
  try {
    const full = await savesApi.get(save.id)
    const file = toLotsFile({
      name: full.name,
      auctionType: full.auctionType,
      typeLabel: full.typeLabel,
      lots: full.lots ?? [],
    })
    downloadText(lotsFileName(full.name), JSON.stringify(file, null, 2))
  } catch (error) {
    fail(error)
  } finally {
    busy.value = null
  }
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('saves.title')"
    :description="t('saves.description')"
    :close-label="t('saves.close')"
    :initial-focus="inlineForms ? `input:enabled` : undefined"
    size="lg"
    icon="book"
    :persistent="busy !== null || load.busy.value"
  >
    <div class="saves">
      <form class="saves__create" novalidate data-test="save-create" @submit.prevent="saveCurrent">
        <div class="saves__name">
          <AInput
            v-model="name"
            :label="t('saves.saveCurrent')"
            :error="nameError"
            :hint="canWrite ? undefined : t('saves.emptyTable')"
            :maxlength="MaxSaveNameLength"
            :disabled="!canWrite"
            size="sm"
          />
        </div>
        <AButton
          type="submit"
          size="sm"
          icon-start="check"
          :disabled="!canWrite"
          :loading="busy === 'create'"
        >
          {{ t('saves.save') }}
        </AButton>
        <AButton
          v-if="taken"
          size="sm"
          variant="secondary"
          :loading="busy === taken.id"
          data-test="save-overwrite-taken"
          @click="overwrite(taken)"
        >
          {{ t('saves.overwriteExisting', { name: taken.name }) }}
        </AButton>
      </form>

      <ABanner v-if="!canLoad" tone="info" compact>{{ t('saves.loadEnded') }}</ABanner>

      <div
        v-if="status === 'loading'"
        aria-busy="true"
        :aria-label="t('saves.loading')"
        class="saves__list"
      >
        <ASkeleton v-for="n in 3" :key="n" shape="block" height="56px" />
      </div>
      <ABanner v-else-if="status === 'error'" tone="danger" compact>
        {{ t('saves.loadFailed') }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="refresh">{{ t('common.retry') }}</AButton>
        </template>
      </ABanner>
      <p v-else-if="saves.length === 0" class="saves__muted">{{ t('saves.none') }}</p>
      <ul v-else class="saves__list" :aria-label="t('saves.listLabel')">
        <li v-for="save in saves" :key="save.id" class="saves__item" data-test="save-item">
          <div class="saves__info">
            <p class="saves__title">
              <strong>{{ save.name }}</strong>
              <ABadge :tone="save.kind === SaveKindNamed ? 'neutral' : 'info'" size="sm">{{
                kindLabel(save.kind)
              }}</ABadge>
            </p>
            <p class="saves__muted a-num">
              {{
                t('saves.summary', {
                  lots: fmt.count('lots', save.lotCount),
                  total: fmt.amount(save.total, hideAmounts),
                  date: fmt.dateTime(save.updatedAt),
                })
              }}
            </p>
            <p v-if="kindHint(save.kind)" class="saves__muted">{{ kindHint(save.kind) }}</p>
          </div>
          <div
            class="saves__actions"
            role="group"
            :aria-label="t('saves.actionsFor', { name: save.name })"
          >
            <AButtonRow v-if="expanded === save.id" stack>
              <AButton
                size="sm"
                :loading="busy === save.id"
                data-test="save-load-replace"
                @click="loadSave(save, 'replace')"
              >
                {{ t('saves.loadReplace') }}
              </AButton>
              <AButton
                size="sm"
                variant="secondary"
                :soft-disabled="busy === save.id"
                data-test="save-load-append"
                @click="loadSave(save, 'append')"
              >
                {{ t('saves.loadAppend') }}
              </AButton>
            </AButtonRow>
            <AButtonRow v-else-if="confirmDelete === save.id" stack align="end">
              <AButton
                size="sm"
                variant="ghost"
                :disabled="busy === save.id"
                @click="confirmDelete = null"
              >
                {{ t('tableTools.cancel') }}
              </AButton>
              <AButton
                size="sm"
                variant="danger-solid"
                icon-start="trash"
                :loading="busy === save.id"
                data-test="save-confirm-delete"
                @click="remove(save)"
              >
                {{ t('saves.confirmDelete') }}
              </AButton>
            </AButtonRow>
            <AButtonRow v-else fill>
              <AButton
                size="sm"
                :variant="inlineForms ? 'secondary' : 'primary'"
                :disabled="!canLoad"
                :soft-disabled="busy !== null"
                data-test="save-load"
                @click="expanded = save.id"
              >
                {{ t('saves.load') }}
              </AButton>
              <AMenu
                :items="menuOf(save)"
                :label="t('saves.actionsFor', { name: save.name })"
                size="sm"
                :soft-disabled="busy !== null"
                data-test="save-more"
                @select="(id) => act(save, id)"
              />
            </AButtonRow>
          </div>
          <p v-if="expanded === save.id" class="saves__hint">{{ t('saves.loadHint') }}</p>
        </li>
      </ul>
    </div>
  </AModal>
</template>

<style scoped>
.saves {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.saves__create {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: var(--space-2);
}

.saves__name {
  flex: 1 1 260px;
}

.saves__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  max-height: 50vh;
  margin: 0;
  padding: 0;
  position: relative;
  overflow-y: auto;
  list-style: none;
}

.saves__item {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2) var(--space-4);
  padding: var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
}

.saves__info {
  flex: 1 1 240px;
  min-width: 0;
}

.saves__title {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  overflow-wrap: anywhere;
}

.saves__muted,
.saves__hint {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.saves__hint {
  flex: 1 1 100%;
}

.saves__actions {
  flex: 0 1 320px;
  min-width: 0;
}

/* "Load" is as wide as its word; on a phone (below) it has the rest of the line. */
@media (min-width: 641px) {
  .saves__actions :deep(.a-button-row--fill > .a-button-row__items) {
    justify-content: flex-end;
  }

  .saves__actions :deep(.a-button-row--fill > .a-button-row__items > .a-button) {
    flex: none;
    min-width: 112px;
  }
}

/* A phone: the save's words, then its buttons over the whole width; one scroll area, the sheet. */
@media (max-width: 640px) {
  .saves__actions {
    flex-basis: 100%;
  }

  .saves__list {
    max-height: none;
    overflow-y: visible;
  }
}
</style>
