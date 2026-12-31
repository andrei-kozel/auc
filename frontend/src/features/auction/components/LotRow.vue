<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AChip, AConsoleLogo, AIcon, AIconButton, AInput, ATd, ATr } from '@/shared/ui'
import { MaxLotNameLength, type Lot } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useSettingsStore } from '@/features/settings/store'
import { contributorsOf } from '../derive'
import { paidCountOf } from '../paidBids'
import { useCommand } from '../useCommand'
import { chipType, lotTypeLabel } from '../auctionTypes'
import { useAuctionStore } from '../store'
import { useCapabilities } from '../useCapabilities'
import { useActorBadges } from '../useActorBadges'
import { BidDragType } from '../amountInput'
import { draggingBid } from '../dragState'
import ContributorsPopover from './ContributorsPopover.vue'
import LotActionsMenu from './LotActionsMenu.vue'
import LockPercentPopover from './LockPercentPopover.vue'
import ActorBadge from './ActorBadge.vue'

/** One row of the lot table (design 1): also a drop target for queued bids. */
const props = defineProps<{
  lot: Lot
  /** Winning chance in percent, null = "—". */
  chance: number | null
  leader: boolean
  showChances: boolean
  hideAmounts: boolean
  readonly: boolean
  /** Highest chance on the board, to scale the bar. */
  maxChance: number
}>()
const emit = defineEmits<{
  dropBid: [bidId: string]
  bids: []
  merge: []
  /** An inline rename started or ended: the board keeps this row visible meanwhile. */
  editing: [on: boolean]
}>()

const { t } = useI18n()
const fmt = useFormat()
const rename = useCommand()
const pin = useCommand()
const caps = useCapabilities()
const badges = useActorBadges()
/** Who else changed this lot in the last seconds (M4-07). */
const badge = computed(() => badges.lot(props.lot.id))

// What this viewer may do with the lot (M4-03); nothing on a read-only board.
const canRename = computed(() => !props.readonly && caps.canCommand('lot.rename'))
const canPin = computed(() => !props.readonly && caps.canCommand('lot.pin'))
const canLock = computed(() => !props.readonly && caps.canCommand('lot.lock'))
/** A drop target for queued bids. */
const canPlace = computed(() => !props.readonly && caps.canCommand('queue.place'))

const editing = ref(false)
watch(editing, (on) => emit('editing', on))
onBeforeUnmount(() => {
  if (editing.value) emit('editing', false)
})
const draft = ref('')
const input = ref<InstanceType<typeof AInput>>()
const renameTrigger = ref<InstanceType<typeof AIconButton>>()

/** Leaves the rename form and puts focus back on its pencil button. */
async function stopRename() {
  editing.value = false
  await nextTick()
  ;(renameTrigger.value?.$el as HTMLElement | undefined)?.focus()
}

// The auction ended (here or elsewhere), or the viewer lost editLots: no more renaming.
watch(canRename, (on) => {
  if (!on) editing.value = false
})
const dropping = ref(false)

const contributors = computed(() => contributorsOf(props.lot))
/** Per-bid amounts (drop hint, per-person sums) masked; the lot total follows `hideAmounts`. */
const hideBidAmounts = computed(() => caps.hideBidAmounts(props.hideAmounts))
/** Channel-point bids in this lot (M3-05): removing the lot asks about them. */
const hasPaid = computed(() => paidCountOf(props.lot) > 0)
const store = useAuctionStore()
const settings = useSettingsStore()
const typeText = computed(() =>
  // On a moderated board the settings are the moderator's own, not the streamer's.
  lotTypeLabel(
    props.lot.type,
    store.meta,
    t,
    caps.streamer() ? settings.settings.auctionTypes : [],
  ),
)
// Hidden amounts also hide chances: they reveal the standings (QA BUG-12).
const chanceText = computed(() =>
  props.hideAmounts ? '•••' : props.chance === null ? '—' : `${fmt.pct(props.chance)}%`,
)
const barWidth = computed(() =>
  props.chance === null || props.maxChance <= 0
    ? 0
    : Math.min(100, (props.chance / props.maxChance) * 100),
)

async function startRename() {
  if (!canRename.value) return
  draft.value = props.lot.name
  editing.value = true
  await nextTick()
  input.value?.focus()
}

async function saveName() {
  if (rename.busy.value) return
  const name = draft.value.trim()
  if (!name || name === props.lot.name) {
    await stopRename()
    return
  }
  if (await rename.run('lot.rename', { lotId: props.lot.id, name })) await stopRename()
}

function togglePin() {
  void pin.run('lot.pin', { lotId: props.lot.id, pinned: !props.lot.pinned })
}

function accepts(event: DragEvent): boolean {
  return canPlace.value && Boolean(event.dataTransfer?.types.includes(BidDragType))
}

function onDragOver(event: DragEvent) {
  if (!accepts(event)) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
  dropping.value = true
}

function onDragLeave(event: DragEvent) {
  const next = event.relatedTarget as Node | null
  if (next && (event.currentTarget as HTMLElement).contains(next)) return
  dropping.value = false
}

function onDrop(event: DragEvent) {
  dropping.value = false
  if (!accepts(event)) return
  event.preventDefault()
  const bidId = event.dataTransfer?.getData(BidDragType)
  if (bidId) emit('dropBid', bidId)
}
</script>

<template>
  <ATr
    :highlighted="leader"
    class="lot-row"
    :class="{ 'lot-row--drop': dropping }"
    :data-lot-id="lot.id"
    data-test="lot-row"
    @dragover="onDragOver"
    @dragenter="onDragOver"
    @dragleave="onDragLeave"
    @drop="onDrop"
  >
    <ATd muted numeric class="lot-row__number a-lot-number">#{{ lot.number }}</ATd>
    <ATd class="lot-row__name-cell">
      <form
        v-if="editing"
        class="lot-row__rename"
        @submit.prevent="saveName"
        @keydown.esc.stop="stopRename"
      >
        <div class="lot-row__rename-input">
          <AInput
            ref="input"
            v-model="draft"
            :label="t('lots.renameLabel')"
            hide-label
            :maxlength="MaxLotNameLength"
            size="sm"
          />
        </div>
        <AIconButton
          type="submit"
          icon="check"
          variant="primary"
          size="sm"
          :label="t('lots.save')"
          :soft-disabled="rename.busy.value"
        />
        <AIconButton
          icon="x"
          variant="ghost"
          size="sm"
          :label="t('lots.cancel')"
          @click="stopRename"
        />
      </form>
      <div v-else class="lot-row__name">
        <span v-if="leader" class="lot-row__leader" :title="t('lots.leader')">
          <AIcon name="crown" :size="16" :label="t('lots.leader')" />
        </span>
        <span
          class="lot-row__title"
          :title="lot.name"
          data-test="lot-name"
          @dblclick="startRename"
          >{{ lot.name }}</span
        >
        <AConsoleLogo
          v-if="lot.exclusive"
          :console="lot.exclusive"
          :label="t(`lots.exclusive.${lot.exclusive}`)"
        />
        <span
          v-if="hasPaid"
          class="lot-row__paid"
          :title="t('paidBids.lotMark')"
          data-test="lot-paid"
        >
          <AIcon name="coins" :size="14" :label="t('paidBids.lotMark')" />
        </span>
        <ActorBadge v-if="badge" :badge="badge" />
        <AIconButton
          v-if="canRename"
          ref="renameTrigger"
          class="lot-row__edit"
          icon="pencil"
          variant="ghost"
          size="sm"
          :label="t('lots.rename', { name: lot.name })"
          data-test="lot-rename"
          @click="startRename"
        />
        <span v-if="dropping && draggingBid" class="lot-row__drop-hint a-num">
          {{
            hideBidAmounts || draggingBid.amount === undefined
              ? t('lots.dropHereHidden')
              : t('lots.dropHere', { amount: fmt.num(draggingBid.amount) })
          }}
        </span>
      </div>
    </ATd>
    <ATd class="lot-row__type"
      ><AChip :type="chipType(lot.type)" :title="typeText">{{ typeText }}</AChip></ATd
    >
    <ATd numeric class="lot-row__total">
      <span :class="{ 'a-hidden-amount': hideAmounts }" data-test="lot-total">{{
        fmt.amount(lot.total, hideAmounts)
      }}</span>
    </ATd>
    <ATd v-if="showChances" class="lot-row__chance">
      <span class="lot-row__chance-value a-num" data-test="lot-chance">{{ chanceText }}</span>
      <span v-if="!hideAmounts" class="lot-row__bar" aria-hidden="true">
        <span
          class="lot-row__bar-fill"
          :class="{ 'lot-row__bar-fill--leader': leader }"
          :style="{ transform: `translateX(${barWidth - 100}%)` }"
        />
      </span>
    </ATd>
    <ATd class="lot-row__contributors">
      <ContributorsPopover
        :lot-name="lot.name"
        :contributors="contributors"
        :hide-amounts="hideBidAmounts"
      />
    </ATd>
    <ATd align="end" class="lot-row__actions">
      <template v-if="!readonly">
        <AIconButton
          v-if="canPin"
          icon="pin"
          variant="ghost"
          size="sm"
          :class="{ 'lot-row__pinned': lot.pinned }"
          :label="t('lots.pin', { name: lot.name })"
          :pressed="lot.pinned"
          :soft-disabled="pin.busy.value"
          data-test="lot-pin"
          @click="togglePin"
        />
        <LockPercentPopover v-if="canLock" :lot="lot" :hide-amounts="hideAmounts" />
        <LotActionsMenu :lot="lot" @bids="emit('bids')" @merge="emit('merge')" />
      </template>
      <AIconButton
        v-else
        icon="users"
        variant="ghost"
        size="sm"
        :label="t('lots.bids')"
        @click="emit('bids')"
      />
    </ATd>
  </ATr>
</template>

<style scoped>
.lot-row--drop :deep(td) {
  background: var(--color-accent-soft);
}

.lot-row--drop :deep(td:first-child) {
  box-shadow: inset 2px 0 0 var(--color-accent);
}

/* max-width 0: in an auto-layout table the name column takes the remaining width instead of
   growing with a long unbroken name (QA BUG-08); the title shows the full name. */
.lot-row__name-cell {
  max-width: 0;
  min-width: 0;
}

.lot-row__name {
  display: flex;
  align-items: center;
  gap: var(--space-1-5);
  min-width: 0;
}

.lot-row__paid {
  display: inline-flex;
  flex: none;
  color: var(--color-accent-2);
}

.lot-row__leader {
  display: flex;
  flex: 0 0 auto;
  color: var(--color-accent-fg);
}

.lot-row__title {
  min-width: 0;
  overflow: hidden;
  font-weight: var(--font-weight-medium);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.lot-row__edit {
  flex: 0 0 auto;
  opacity: 0;
}

.lot-row:hover .lot-row__edit,
.lot-row__edit:focus-visible {
  opacity: 1;
}

.lot-row__drop-hint {
  flex: 0 0 auto;
  padding: 0 var(--space-2);
  border-radius: var(--radius-pill);
  background: var(--color-accent);
  color: var(--color-on-accent);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  line-height: 22px;
}

.lot-row__rename {
  display: flex;
  align-items: center;
  gap: var(--space-1-5);
}

.lot-row__rename-input {
  flex: 1 1 auto;
  min-width: 0;
}

/* No wider than a built-in type needs (the column's own width) while the table is narrow: a
   custom type of up to 40 characters ends in an ellipsis and never takes room from the name. */
.lot-row__type {
  max-width: clamp(116px, calc(10vw - 28px), 200px);
}

.lot-row__total {
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-medium);
}

.lot-row__chance {
  min-width: 120px;
}

.lot-row__chance-value {
  margin-right: var(--space-2);
  display: inline-block;
  width: 64px;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
}

.lot-row__bar {
  display: inline-block;
  width: calc(100% - 72px);
  height: 6px;
  overflow: hidden;
  border-radius: var(--radius-pill);
  background: var(--color-surface-3);
  vertical-align: middle;
}

.lot-row__bar-fill {
  display: block;
  height: 100%;
  border-radius: var(--radius-pill);
  background: var(--color-accent-2);
  transition: transform var(--duration-slow) var(--ease-standard);
}

.lot-row__bar-fill--leader {
  background: var(--color-accent);
}

/* A long nickname is cut before the lot's name is. */
.lot-row__contributors {
  max-width: 180px;
}

/* The narrow table (LotTable): no bar beside the chance, contributors keep to their column. */
@container lot-table (max-width: 879px) {
  .lot-row__chance {
    min-width: 0;
  }

  .lot-row__chance-value {
    margin-right: 0;
  }

  .lot-row__bar {
    display: none;
  }

  .lot-row__contributors {
    max-width: var(--lot-col-contributors);
  }
}

/*
 * The actions stay in view where the table's minimum is wider than the lots panel, which
 * then scrolls sideways (windows below 1280 px). The cell sticks to the scroll box's right edge with the row's own background, so the
 * columns that scroll under it do not show through; it changes nothing while the table fits.
 */
.lot-row__actions {
  position: sticky;
  right: 0;
  z-index: 1;
  background: var(--color-surface);
  white-space: nowrap;
  transition: background-color var(--duration-fast) var(--ease-standard);
}

.lot-row:hover > .lot-row__actions {
  background: var(--color-surface-2);
}

.lot-row.a-tr--highlighted > .lot-row__actions,
.lot-row--drop > .lot-row__actions {
  background: var(--color-accent-soft);
}

.lot-row__pinned {
  color: var(--color-accent-fg);
}
</style>
