<script setup lang="ts">
/**
 * The auction's event log (M4-04, m4-design §8): newest first, grouped by command, filtered by
 * person and category, older pages on scroll, and refreshed while open when the auction moves
 * on. Undone entries are greyed with the undo that took them back. Amounts follow the viewer's
 * audience and the streamer's Hide amounts. An action the viewer may undo offers Undo (M4-05),
 * which asks before taking later changes back too (UndoDialog). With Roll back and Undo others,
 * every action but the newest offers "Roll back to here" (M4-06): the preview, then the
 * rollback (RollbackDialog); a rollback's own entry offers Undo like any action.
 */
import { computed, onBeforeUnmount, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABadge,
  ABanner,
  AButton,
  ACheckbox,
  AChip,
  AModal,
  APopover,
  ASelect,
  ASpinner,
} from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { RoleStreamer } from '@/shared/api/contract'
import { useSettingsStore } from '@/features/settings/store'
import { useAiAvailability } from '@/features/ai/availability'
import { useAuthStore } from '@/features/auth/store'
import { useSpinTurning } from '@/features/wheel/useSpinTurning'
import { useAuctionStore } from '../store'
import { useCapabilities } from '../useCapabilities'
import { actorName, describeEntry, groupEntries, type DescribeContext } from './describe'
import type { LogEntry } from '@/shared/api/generated/dto'
import { useEventLog } from './useEventLog'
import { useLogUndo } from './useLogUndo'
import { useLogRollback } from './useLogRollback'
import { mayUndo, undoTargets } from './undo'
import UndoDialog from './UndoDialog.vue'
import RollbackDialog from './RollbackDialog.vue'

const props = defineProps<{
  /** In the page (a phone's Log tab) instead of a panel over the lots (DT-13); `open` says whether it shows. */
  inline?: boolean
}>()
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
const fmt = useFormat()
const store = useAuctionStore()
const settings = useSettingsStore()
const caps = useCapabilities()
const auth = useAuthStore()
const ai = useAiAvailability()

const frame = computed(() => (props.inline ? 'section' : AModal) as Component)
const frameProps = computed(() =>
  props.inline
    ? { 'aria-label': t('log.title') }
    : {
        open: open.value,
        title: t('log.title'),
        closeLabel: t('log.close'),
        placement: 'start' as const,
        icon: 'clock' as const,
      },
)

const auctionId = computed(() => store.live?.meta.id)
const log = useEventLog(auctionId)
const undo = useLogUndo(auctionId, () => log.items.value)
const rollback = useLogRollback(auctionId, () => store.live?.seq ?? 0)

/** May the viewer roll back (Roll back and Undo others, PD-1) on this live auction? */
const canRollback = computed(() => store.isLive && caps.canCommand('rollback'))

/** The categories of the filter, in the order shown. */
const categoryNames = [
  'lots',
  'bids',
  'queue',
  'timer',
  'wheel',
  'paid',
  'undo',
  'rollback',
  'settings',
  'system',
]

const personOptions = computed(() => [
  { value: '', label: t('log.everyone') },
  ...store.team.map((m) => ({
    value: `${m.role === RoleStreamer ? 'streamer' : 'moderator'}:${m.userId}`,
    label: m.name || t('log.deletedUser'),
  })),
  { value: 'integration', label: t('log.twitch') },
  // Not offered while AI checks are switched off, unless it is the filter in use.
  ...(ai.available || log.actor.value === 'ai' ? [{ value: 'ai', label: t('log.ai') }] : []),
  { value: 'system', label: t('log.system') },
])

const categoriesText = computed(() => {
  const chosen = log.categories.value
  if (chosen.length === 0) return t('log.allCategories')
  if (chosen.length > 2) return t('log.nCategories', { n: fmt.num(chosen.length) })
  return chosen.map((c) => t(`log.categories.${c}`)).join(', ')
})

function toggleCategory(name: string, on: boolean) {
  const set = new Set(log.categories.value)
  if (on) set.add(name)
  else set.delete(name)
  log.categories.value = categoryNames.filter((c) => set.has(c))
}

/**
 * The log knows a spin's result as soon as it is drawn. While its wheel turns, the entry only says
 * that it does; so does an entry this tab has not heard of over the socket yet.
 */
const spinTurning = useSpinTurning(computed(() => store.spin))
function isTurning(seq: number): boolean {
  if (seq > (store.live?.seq ?? 0)) return true
  return spinTurning.value && seq === store.spin?.seq
}

const ctx = computed<DescribeContext>(() => ({
  t: (key, values, plural) =>
    plural === undefined ? t(key, values ?? {}) : t(key, values ?? {}, plural),
  num: fmt.num,
  pct: fmt.pct,
  people: log.people.value,
  lots: log.lots.value,
  amountsHidden: caps.hideBidAmounts(settings.effectiveHideAmounts),
  displayHidden: settings.effectiveHideAmounts,
  turning: isTurning,
}))

/** The seqs Undo sends for a group, or none when the viewer cannot undo it here. */
function undoableSeqs(entries: LogEntry[]): number[] {
  if (!store.isLive) return []
  const targets = undoTargets(entries)
  const userId = auth.me?.user?.id
  const allowed = entries
    .filter((e) => targets.includes(e.seq))
    .every((e) => mayUndo(e.actor, store.viewer, userId))
  return allowed ? targets : []
}

const filtered = computed(() => log.actor.value !== '' || log.categories.value.length > 0)

const groups = computed(() => {
  const raw = groupEntries(log.items.value)
  return raw.map((g, index) => {
    const first = g.entries[g.entries.length - 1]! // the command's first event (oldest)
    const maxSeq = g.entries[0]!.seq // entries are newest first
    const incomplete =
      filtered.value ||
      (Boolean(log.nextBefore.value) &&
        (index === raw.length - 1 || !g.entries.some((e) => e.seq === g.cmdSeq)))
    return {
      key: g.cmdSeq,
      maxSeq,
      incomplete,
      undo: undoableSeqs(g.entries),
      // "Roll back to here": the state right after this action; not for the newest one.
      rollback: canRollback.value && maxSeq < (store.live?.seq ?? 0),
      actor: actorName(first.actor, ctx.value),
      at: first.at,
      seq: first.seq,
      entries: g.entries
        .slice()
        .reverse()
        .map((e) => ({ entry: e, lines: describeEntry(e, ctx.value) })),
    }
  })
})

function onUndo(group: { key: number; maxSeq: number; incomplete: boolean; undo: number[] }) {
  if (group.incomplete) {
    void undo.startGroup(group.key, group.maxSeq, undoableSeqs)
    return
  }
  undo.start(group.undo)
}

function onRollback(group: { key: number; maxSeq: number; incomplete: boolean }) {
  if (group.incomplete) {
    void rollback.startGroup(group.key, group.maxSeq)
    return
  }
  rollback.start(group.maxSeq)
}

/** The undo dialog's hint "roll back to before #seq": its preview replaces the dialog. */
function onRollbackInstead(toSeq: number) {
  undo.close()
  rollback.start(toSeq)
}

/** The undo dialog's hint "undo the rollback #seq": that rollback's undo, through the same flow. */
function onUndoRollback(seq: number) {
  undo.close()
  undo.start([seq])
}

/** The log's context with the names of dependents fetched for the undo dialog. */
const undoCtx = computed<DescribeContext>(() => ({
  ...ctx.value,
  people: { ...undo.people.value, ...ctx.value.people },
  lots: { ...undo.lots.value, ...ctx.value.lots },
}))

// Open, or a filter changed: start from the newest page.
watch(
  () => [open.value, auctionId.value, log.actor.value, log.categories.value] as const,
  ([isOpen]) => {
    if (isOpen) void log.reload()
  },
)

/** An undo or a rollback happened since the last refresh: it marks entries of any age. */
let flagsChanged = false
let lastEventSeq = 0
const stopEvents = store.onLiveEvents((events) => {
  lastEventSeq = events[events.length - 1]?.seq ?? lastEventSeq
  if (events.some((e) => e.type === 'UndoApplied' || e.type === 'RolledBack')) flagsChanged = true
})

watch(
  open,
  (isOpen) => {
    if (isOpen) ai.refresh()
  },
  { immediate: true },
)

// The auction moved on while the log is open: refresh the newest page, at most every 500 ms.
let timer: ReturnType<typeof setTimeout> | undefined
watch(
  () => store.live?.seq,
  (seq, prev) => {
    // A snapshot (a reconnect) skipped events: an undo may be among them.
    if (seq !== lastEventSeq) flagsChanged = true
    if (!open.value || seq === undefined || seq === prev || timer) return
    timer = setTimeout(() => {
      timer = undefined
      if (open.value) void log.refreshNewest(flagsChanged)
      flagsChanged = false
    }, 500)
  },
)

// Older pages load when the end of the list scrolls into view; the button stays as a fallback.
const sentinel = ref<HTMLElement>()
let observer: IntersectionObserver | undefined
watch(sentinel, (el) => {
  observer?.disconnect()
  observer = undefined
  if (!el || typeof IntersectionObserver === 'undefined') return
  observer = new IntersectionObserver((entries) => {
    if (!log.failed.value && entries.some((e) => e.isIntersecting)) void log.loadMore()
  })
  observer.observe(el)
})

onBeforeUnmount(() => {
  observer?.disconnect()
  stopEvents()
  if (timer) clearTimeout(timer)
})
</script>

<template>
  <component :is="frame" v-bind="frameProps" @update:open="(on: boolean) => (open = on)">
    <div class="log" :class="{ 'log--beside': !inline }" data-test="event-log">
      <div class="log__filters">
        <ASelect
          v-model="log.actor.value"
          :label="t('log.person')"
          :hide-label="!inline"
          :options="personOptions"
          size="sm"
          data-test="log-person"
        />
        <!-- Beside the board: one line, two lists. -->
        <APopover v-if="!inline" :label="t('log.categoriesLabel')" :width="220">
          <template #trigger="{ toggle, triggerProps }">
            <AButton
              variant="secondary"
              size="sm"
              icon-end="chevron-down"
              truncate
              class="log__categories"
              :aria-label="`${t('log.categoriesLabel')}: ${categoriesText}`"
              v-bind="triggerProps"
              data-test="log-categories"
              @click="toggle"
            >
              {{ categoriesText }}
            </AButton>
          </template>
          <div class="log__choices">
            <ACheckbox
              v-for="c in categoryNames"
              :key="c"
              :model-value="log.categories.value.includes(c)"
              :label="t(`log.categories.${c}`)"
              :data-test="`log-category-${c}`"
              @update:model-value="(on: boolean) => toggleCategory(c, on)"
            />
          </div>
        </APopover>
        <div v-else class="log__chips" role="group" :aria-label="t('log.categoriesLabel')">
          <AChip
            v-for="c in categoryNames"
            :key="c"
            :pressed="log.categories.value.includes(c)"
            :data-test="`log-category-${c}`"
            @toggle="(on) => toggleCategory(c, on)"
          >
            {{ t(`log.categories.${c}`) }}
          </AChip>
        </div>
      </div>

      <ABanner v-if="log.failed.value" tone="danger" data-test="log-failed">
        {{ t('log.failed') }} {{ apiErrorMessage(log.failed.value, t) }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="log.reload()">
            {{ t('common.retry') }}
          </AButton>
        </template>
      </ABanner>

      <ol v-if="groups.length" class="log__list" data-test="log-list">
        <li v-for="g in groups" :key="g.key" class="log__group" :data-test="`log-group-${g.key}`">
          <div class="log__head">
            <span class="log__actor" data-testid="truncation-check">{{ g.actor }}</span>
            <time class="log__time a-num" :datetime="g.at">{{ fmt.time(g.at) }}</time>
            <span class="log__seq a-num">#{{ g.seq }}</span>
          </div>
          <div
            v-for="{ entry, lines } in g.entries"
            :key="entry.seq"
            class="log__entry"
            :class="{ 'log__entry--undone': entry.undoneBy || entry.rolledBackBy }"
            :data-test="`log-entry-${entry.seq}`"
          >
            <p v-for="(line, i) in lines" :key="i" class="log__line">{{ line }}</p>
            <ABadge v-if="entry.undoneBy" tone="neutral" data-test="log-undone">
              {{ t('log.undoneBy', { seq: entry.undoneBy }) }}
            </ABadge>
            <ABadge v-else-if="entry.rolledBackBy" tone="neutral">
              {{ t('log.rolledBackBy', { seq: entry.rolledBackBy }) }}
            </ABadge>
          </div>
          <div v-if="g.undo.length || g.rollback" class="log__actions">
            <AButton
              v-if="g.undo.length"
              variant="ghost"
              size="sm"
              icon-start="undo"
              :aria-label="t('log.undo.actionLabel', { seq: g.seq })"
              :disabled="undo.busy.value"
              :data-test="`log-undo-${g.key}`"
              @click="onUndo(g)"
            >
              {{ t('log.undo.action') }}
            </AButton>
            <AButton
              v-if="g.rollback"
              variant="ghost"
              size="sm"
              icon-start="reset"
              :aria-label="t('rollback.actionLabel', { seq: g.maxSeq })"
              :disabled="rollback.busy.value"
              :data-test="`log-rollback-${g.key}`"
              @click="onRollback(g)"
            >
              {{ t('rollback.action') }}
            </AButton>
          </div>
        </li>
      </ol>
      <p
        v-else-if="!log.loading.value && !log.failed.value"
        class="log__empty"
        data-test="log-empty"
      >
        {{ filtered ? t('log.emptyFiltered') : t('log.empty') }}
      </p>

      <div v-if="log.loading.value" class="log__more" aria-live="polite">
        <ASpinner :label="t('log.loading')" />
      </div>
      <div v-else-if="log.nextBefore.value" ref="sentinel" class="log__more">
        <AButton variant="secondary" size="sm" data-test="log-more" @click="log.loadMore()">
          {{ t('log.loadMore') }}
        </AButton>
      </div>
    </div>
  </component>
  <UndoDialog
    v-model:open="undo.open.value"
    :ask="undo.ask.value"
    :entries="undo.dependentEntries.value"
    :ctx="undoCtx"
    :busy="undo.busy.value"
    :loading="undo.loadingEntries.value"
    :can-rollback="canRollback"
    @confirm="undo.confirm()"
    @close="undo.close()"
    @rollback="onRollbackInstead"
    @undo-rollback="onUndoRollback"
  />
  <RollbackDialog
    v-model:open="rollback.open.value"
    :to-seq="rollback.toSeq.value"
    :preview="rollback.preview.value"
    :loading="rollback.loading.value"
    :error="rollback.error.value"
    :changed="rollback.changed.value"
    :busy="rollback.busy.value"
    :can-confirm="rollback.canConfirm.value"
    @confirm="rollback.confirm()"
    @close="rollback.close()"
    @retry="rollback.retry()"
  />
</template>

<style scoped>
.log {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.log__filters {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

/*
 * Over the lots (DT-13): short entries, and with a mouse their two buttons come over the upper right
 * corner on hover and keyboard focus. Without hover they stay under the entry.
 */
.log--beside {
  gap: var(--space-3);
}

.log--beside .log__filters {
  position: sticky;
  top: calc(-1 * var(--space-1));
  z-index: var(--z-raised);
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--space-2);
  padding-block: var(--space-1);
  background: var(--color-surface);
}

.log--beside .log__filters :deep(.a-popover) {
  display: flex;
  min-width: 0;
}

.log .log__categories {
  flex: 1 1 auto;
  min-width: 0;
  border-color: var(--color-border-strong);
  background: var(--color-surface-2);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-regular);
}

.log__categories :deep(.a-button__content) {
  flex: 1;
  justify-content: space-between;
}

.log__choices {
  display: flex;
  flex-direction: column;
}

.log__choices > * {
  align-items: center;
  min-height: 32px;
}

.log--beside .log__list {
  gap: var(--space-1);
}

.log--beside .log__group {
  position: relative;
  gap: 0;
  padding: var(--space-2) var(--space-3);
}

@media (hover: hover) {
  .log--beside .log__actions {
    position: absolute;
    top: var(--space-1);
    right: var(--space-1);
    margin: 0;
    border-radius: var(--radius-sm);
    background: var(--color-surface-3);
    opacity: 0;
  }

  .log--beside .log__group:is(:hover, :focus-within) .log__actions {
    opacity: 1;
  }
}

.log__chips {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

/* A phone: one row that slides sideways; its cut and faded end says there is more (UX-12). */
@media (max-width: 640px) {
  .log__chips {
    position: relative;
    flex-wrap: nowrap;
    margin-inline-end: calc(-1 * var(--space-3));
    padding: var(--space-1) var(--space-8) var(--space-1) var(--space-1);
    margin-inline-start: calc(-1 * var(--space-1));
    overflow-x: auto;
    scrollbar-width: none;
    mask-image: linear-gradient(to left, transparent, black var(--space-8));
  }

  .log__chips > * {
    flex: none;
  }
}

.log__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: 0;
  margin: 0;
  list-style: none;
}

.log__group {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-3);
  border-radius: var(--radius-md);
  background: var(--color-surface-2);
}

.log__head {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--space-2);
}

/* Under the entry: next to the name they broke into rows of their own on a phone. */
.log__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
  /* The words line up with the text above; the buttons' own padding reaches out. */
  margin-inline-start: calc(-1 * var(--space-3));
}

.log__actor {
  min-width: 0;
  overflow-wrap: anywhere;
  font-weight: var(--font-weight-medium);
}

.log__time,
.log__seq {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.log__seq {
  margin-left: auto;
}

.log__entry {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--space-1);
}

.log__entry--undone .log__line {
  color: var(--color-text-3);
  text-decoration: line-through;
}

.log__line {
  margin: 0;
  overflow-wrap: anywhere;
}

.log__empty {
  color: var(--color-text-2);
}

.log__more {
  display: flex;
  justify-content: center;
  padding: var(--space-2);
}
</style>
