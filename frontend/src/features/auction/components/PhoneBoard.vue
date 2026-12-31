<script setup lang="ts">
import { computed, nextTick, ref, useId, useSlots, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AEmptyState, AIconButton, AInput, AModal, ATabs } from '@/shared/ui'
import type { Bid, Lot } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import EventLogPanel from '../log/EventLogPanel.vue'
import { useAuctionStore } from '../store'
import { useCapabilities } from '../useCapabilities'
import type { BoardTimerProps } from '../useBoardTimer'
import AddLotForm from './AddLotForm.vue'
import BidQueue from './BidQueue.vue'
import LotCards from './LotCards.vue'
import LotTools from './LotTools.vue'
import PhoneTimer from './PhoneTimer.vue'

/**
 * The board in one column (UX-05), for the streamer and for a moderator (M4-08, m4-design §8):
 * the timer and the tabs Bids, Lots and Log stay in view, the lists scroll with the page. No drag
 * and drop. A moderator's Team is a fourth tab (the `team` slot). The dialogs belong to the parent;
 * every control follows the viewer's permissions. A viewer who cannot run the timer has the time in
 * the header (PhoneHeader); an ended auction has none, and no Bids tab once no bid is left (PG-10).
 */
const props = defineProps<{
  timer: BoardTimerProps
  bids: Bid[]
  queueSort: string
  lots: Lot[]
  showChances: boolean
  hideAmounts: boolean
  readonly: boolean
  /** Leave the export out: it would reveal hidden amounts. */
  hideExport?: boolean
  lotsEmpty: string
}>()
const emit = defineEmits<{
  'update:queueSort': [value: string]
  split: [bid: Bid]
  bids: [lotId: string]
  merge: [lotId: string]
}>()
const search = defineModel<string>('search', { required: true })

type Tab = 'bids' | 'lots' | 'log' | 'team'

const { t } = useI18n()
const fmt = useFormat()
const store = useAuctionStore()
const caps = useCapabilities()
const slots = useSlots()

const tab = ref<Tab>(props.readonly && !store.pending.length ? 'lots' : 'bids')
const adding = ref(false)
const clock = ref<InstanceType<typeof PhoneTimer>>()
const queue = ref<InstanceType<typeof BidQueue>>()
const searchInput = ref<InstanceType<typeof AInput>>()
const tools = ref<InstanceType<typeof LotTools>>()
const formId = useId()
const start = ref<HTMLElement>()

const canAddLot = computed(() => !props.readonly && caps.canCommand('lot.add'))
/** A moderator reads the log of the live auction only (PD-16), the streamer an ended one's too. */
const canReadLog = computed(() => store.isLive || caps.streamer())

const hasTimer = computed(() => store.isLive && !props.timer.readonly)
const hasBids = computed(() => store.isLive || store.pending.length > 0)

const tabs = computed<{ id: Tab; label: string; count?: number }[]>(() => [
  ...(hasBids.value
    ? [{ id: 'bids' as const, label: t('boardTabs.bids'), count: store.pending.length }]
    : []),
  { id: 'lots', label: t('boardTabs.lots'), count: store.lotCount },
  ...(canReadLog.value ? [{ id: 'log' as const, label: t('boardTabs.log') }] : []),
  ...(slots.team ? [{ id: 'team' as const, label: t('boardTabs.team') }] : []),
])
watch(tabs, (now) => {
  if (!now.some((item) => item.id === tab.value)) tab.value = hasBids.value ? 'bids' : 'lots'
})
watch(canAddLot, (can) => {
  if (!can) adding.value = false
})

// Another list starts at its top, not where the last one was scrolled to; the auction's name
// above the timer stays out of view if it was.
watch(tab, async () => {
  await nextTick()
  if (!start.value) return
  const sticks = parseFloat(getComputedStyle(start.value).scrollMarginTop) || 0
  const top = start.value.getBoundingClientRect().top - sticks
  if (top < 0) window.scrollTo({ top: window.scrollY + top })
})

async function show(name: Tab, then: () => unknown) {
  tab.value = name
  await nextTick()
  then()
}

defineExpose({
  toggle: () => clock.value?.toggle(),
  reset: () => clock.value?.reset(),
  add: (steps: number) => clock.value?.add(steps),
  focusQueue: () => show('bids', () => queue.value?.focusQueue()),
  focusAdd: () => show('bids', () => queue.value?.focusAdd()),
  focusSearch: () => show('lots', () => searchInput.value?.focus()),
  focusAddLot: () =>
    show('lots', () => {
      if (canAddLot.value) adding.value = true
    }),
})
</script>

<template>
  <div
    class="phone"
    :class="{ 'phone--timer': hasTimer, 'phone--clock': store.isLive && !hasTimer }"
    data-test="phone-board"
  >
    <div ref="start" class="phone__start" />
    <div v-if="hasTimer" class="phone__timer">
      <PhoneTimer ref="clock" v-bind="timer" />
    </div>

    <ATabs v-model="tab" :tabs="tabs" :label="t('boardTabs.label')" class="phone__tabs">
      <template #bids>
        <BidQueue
          ref="queue"
          flat
          :bids="bids"
          :sort="queueSort"
          :readonly="readonly"
          :hide-amounts="hideAmounts"
          @update:sort="(value) => emit('update:queueSort', value)"
          @split="(bid) => emit('split', bid)"
        />
      </template>

      <template #lots>
        <div class="phone__lots" data-test="phone-lots">
          <div class="phone__tools">
            <div class="phone__search">
              <AInput
                ref="searchInput"
                v-model="search"
                type="search"
                variant="search"
                icon-start="search"
                :label="t('lotsPanel.search')"
                hide-label
                :placeholder="t('lotsPanel.searchPlaceholder')"
                enterkeyhint="search"
                data-test="phone-lot-search"
              />
            </div>
            <AIconButton
              v-if="canAddLot"
              icon="plus"
              size="lg"
              :label="t('moderating.lots.add')"
              aria-haspopup="dialog"
              data-test="phone-add-lot"
              @click="adding = true"
            />
            <LotTools ref="tools" compact :hide-export="hideExport" />
          </div>
          <LotCards
            v-if="lots.length"
            compact
            :lots="lots"
            :readonly="readonly"
            :hide-amounts="hideAmounts"
            :show-chances="showChances"
            @bids="(id) => emit('bids', id)"
            @merge="(id) => emit('merge', id)"
          />
          <AEmptyState
            v-else-if="search.trim()"
            :title="t('lots.noMatchesTitle', { query: search.trim() })"
            :description="t('lots.noMatchesDescription')"
            icon="search"
            compact
            :heading-level="2"
          />
          <AEmptyState
            v-else
            :title="t('lots.emptyTitle')"
            :description="lotsEmpty"
            icon="gavel"
            compact
            :heading-level="2"
          >
            <AButtonRow v-if="canAddLot" stack class="phone__first">
              <AButton icon-start="plus" data-test="lots-empty-add" @click="adding = true">{{
                t('moderating.lots.add')
              }}</AButton>
              <AButton
                v-if="tools?.canImport"
                variant="secondary"
                data-test="lots-empty-import"
                @click="tools?.openImport()"
                >{{ t('lots.importList') }}</AButton
              >
            </AButtonRow>
          </AEmptyState>
          <p v-if="search.trim() && lots.length" class="phone__shown a-num">
            {{
              t('lotsPanel.shown', {
                shown: fmt.num(lots.length),
                total: fmt.num(store.lotCount),
              })
            }}
          </p>
        </div>
      </template>

      <template v-if="canReadLog" #log>
        <EventLogPanel :open="tab === 'log'" inline />
      </template>

      <template v-if="$slots.team" #team><slot name="team" /></template>
    </ATabs>

    <AModal
      v-if="canAddLot"
      v-model:open="adding"
      :title="t('moderating.lots.add')"
      :close-label="t('tableTools.close')"
      size="sm"
      initial-focus="input"
    >
      <AddLotForm sheet :form-id="formId" @done="adding = false" />
      <template #footer>
        <AButton type="submit" block :form="formId" icon-start="plus" data-test="add-lot-submit">
          {{ t('moderating.lots.add') }}
        </AButton>
      </template>
    </AModal>
  </div>
</template>

<style scoped>
.phone {
  --phone-timer-height: 64px;
  /* What sticks above the tabs: nothing, the timer, or the header with the time in it. */
  --phone-top: 0px;
  min-width: 0;
}

/* The timer brings its own gap: it needs one when it sticks to the top. */
.phone--timer {
  --phone-top: calc(var(--phone-timer-height) + var(--space-2));
  margin-top: calc(-1 * var(--space-2));
}

.phone--clock {
  --phone-top: calc(var(--touch-target-min) + 2 * var(--space-2));
}

/* Where a list starts: the timer, or below the header that sticks. */
.phone--clock .phone__start {
  scroll-margin-top: var(--phone-top);
}

/* The timer and the tabs stay in view; the page's own background hides the cards under them. */
.phone__timer {
  position: sticky;
  top: 0;
  z-index: var(--z-sticky);
  height: var(--phone-top);
  padding-top: var(--space-2);
  background: var(--color-bg);
}

.phone__tabs :deep(.a-tabs__list) {
  position: sticky;
  top: var(--phone-top);
  z-index: var(--z-sticky);
  gap: 0;
  background: var(--color-bg);
}

/* Tabs share the width by the length of their words. */
.phone__tabs :deep(.a-tabs__tab) {
  flex: 1 1 auto;
  justify-content: center;
  min-height: var(--touch-target-min);
}

.phone__tabs :deep(.a-tabs__panel) {
  padding-top: var(--space-2);
}

/* Tabbing backwards stops below what sticks to the top, not under it. */
.phone__tabs :deep(.a-tabs__panel :is(a, button, input, select, article)) {
  scroll-margin-top: calc(var(--phone-top) + var(--touch-target-min) + var(--space-2));
}

/* A phone on its side has no height to spare and width for both: the timer and the tabs share a
   line. */
@media (max-height: 500px) and (min-width: 560px) {
  .phone--timer {
    --phone-timer-height: 52px;
    --phone-timer-width: clamp(270px, 42%, 340px);
  }

  .phone__timer {
    width: var(--phone-timer-width);
  }

  .phone--timer .phone__tabs {
    margin-top: calc(-1 * var(--phone-top));
  }

  .phone--timer .phone__tabs :deep(.a-tabs__list) {
    top: 0;
    height: var(--phone-top);
    margin-inline-start: var(--phone-timer-width);
    padding: var(--space-2) 0 0 var(--space-3);
  }

  .phone--timer .phone__tabs :deep(.a-tabs__tab) {
    height: 100%;
  }

  .phone--timer .phone__tabs :deep(.a-tabs__panel :is(a, button, input, select, article)) {
    scroll-margin-top: calc(var(--phone-top) + var(--space-2));
  }
}

.phone__lots {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.phone__tools {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.phone__search {
  flex: 1 1 0;
  min-width: 0;
}

/* The row measures itself, so the empty state cannot size it. */
.phone__first {
  flex: 0 1 auto;
  width: 400px;
}

.phone__shown {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}
</style>
