<script setup lang="ts">
import { useIntegrationsStore } from '@/features/integrations/store'
import { computed, nextTick, onBeforeUnmount, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABadge,
  AButton,
  AEmptyState,
  AIconButton,
  AMenu,
  AModal,
  useFocusRecovery,
} from '@/shared/ui'
import type { Bid } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import BidCard from './BidCard.vue'
import AddQueueBidForm from './AddQueueBidForm.vue'
import QueueFilterBar from './QueueFilterBar.vue'
import { useShortcuts } from '../shortcuts'
import { closeAllChecks } from '../openChecks'
import { useCapabilities } from '../useCapabilities'
import { useQueueFilter } from '../useQueueFilter'
import { useOlderRules } from '@/features/ai/useOlderRules'

/**
 * "Incoming bids" (design 1): the pending queue in the chosen order, plus manual entry. On a phone
 * (`flat`, PG-01, PG-08) its tab has the title and the count: one line holds the AI filter or the
 * order, sort and "+", and a bid is typed in a sheet from the bottom.
 */
const props = defineProps<{
  bids: Bid[]
  sort: string
  readonly: boolean
  hideAmounts: boolean
  /** On a phone: no panel and no scrolling of its own, the cards lie on the page. */
  flat?: boolean
}>()
const emit = defineEmits<{ 'update:sort': [value: string]; split: [bid: Bid] }>()

const { t } = useI18n()
const { shortcutTitle, iconTitle } = useShortcuts()
const fmt = useFormat()
const caps = useCapabilities()
const adding = ref(false)
/** Manual entry: live, and the viewer may add queued bids (changeAmounts, M4-03). */
const canAdd = computed(() => !props.readonly && caps.canCommand('queue.add'))
/** Cards rendered at once; more on request, so 1,000 queued bids never become 1,000 cards. */
const pageSize = 50
const shown = ref(pageSize)
const { filter, available: filterShown, counts, filtered } = useQueueFilter(() => props.bids)
const visibleBids = computed(() =>
  filtered.value.length > shown.value ? filtered.value.slice(0, shown.value) : filtered.value,
)
/** Only the streamer may read the rules without asking for someone else's. */
const { isOlder } = useOlderRules(() => props.bids, caps.streamer)
const list = ref<HTMLElement>()
const heading = ref<HTMLElement>()
const addToggle = ref<InstanceType<typeof AIconButton>>()
// After a placed/deleted card disappears, keep focus on the card now in its place; after the
// last one, on "Add bid" (else the heading), never on the page itself.
useFocusRecovery(
  list,
  'li',
  visibleBids,
  () => (addToggle.value?.$el as HTMLElement | undefined) ?? heading.value,
)
const hidden = computed(() => Math.max(0, filtered.value.length - shown.value))
const form = ref<InstanceType<typeof AddQueueBidForm>>()
const formId = useId()

const sortNames = computed(() => ({
  oldest: t('queue.sortOldest'),
  newest: t('queue.sortNewest'),
  lowest: t('queue.sortLowest'),
  highest: t('queue.sortHighest'),
}))
const sortItems = computed(() =>
  Object.entries(sortNames.value).map(([id, label]) => ({
    id,
    label,
    checked: id === props.sort,
    test: `queue-sort-${id}`,
  })),
)
const sortName = computed(() => sortNames.value[props.sort as keyof typeof sortNames.value] ?? '')
const sortLabel = computed(() => t('queue.sortLabel', { value: sortName.value }))

async function focusAdd() {
  if (!canAdd.value) return
  adding.value = true
  await new Promise((resolve) => setTimeout(resolve))
  form.value?.focus()
}

/** Closes manual entry and puts focus back on "Add bid", so Enter opens it again. */
async function closeAdd() {
  adding.value = false
  await nextTick()
  ;(addToggle.value?.$el as HTMLElement | undefined)?.focus()
}

/** Moves focus to the first queued bid (or the heading when the queue is empty). */
function focusQueue() {
  // "Bids are still waiting": all of them, not only the filtered ones.
  filter.value = 'all'
  // After a dialog closes it returns focus to its opener first; move on after that.
  setTimeout(() => {
    const button = 'button:not([disabled])'
    // On a desktop the bid's own button, not the title AI found above it.
    const first =
      (!props.flat && list.value?.querySelector<HTMLElement>(`.bid-card__actions ${button}`)) ||
      list.value?.querySelector<HTMLElement>(`li ${button}`)
    ;(first ?? heading.value)?.focus()
    heading.value?.scrollIntoView?.({ block: 'nearest' })
  })
}

onBeforeUnmount(closeAllChecks)

defineExpose({ focusAdd, focusQueue })

/** Twitch connected: the empty queue no longer promises channel points "with integrations". */
const integrations = useIntegrationsStore()
const twitchConnected = computed(() => integrations.connected)
</script>

<template>
  <section
    class="queue"
    :class="{ 'queue--flat': flat }"
    :aria-labelledby="'queue-title'"
    data-test="bid-queue"
  >
    <div class="queue__head">
      <h2
        id="queue-title"
        ref="heading"
        class="queue__title"
        :class="{ 'a-visually-hidden': flat }"
        :title="
          flat || !bids.length
            ? undefined
            : shortcutTitle(t('hotkeys.actions.focusQueue'), 'focusQueue')
        "
        tabindex="-1"
      >
        {{ t('queue.title') }}
      </h2>
      <template v-if="flat">
        <QueueFilterBar v-if="filterShown" v-model="filter" :counts="counts" slim />
        <span v-else class="queue__order" aria-hidden="true">{{ sortName }}</span>
      </template>
      <ABadge
        v-else
        tone="accent"
        variant="solid"
        size="sm"
        numeric
        :aria-label="t('queue.count', { count: bids.length })"
      >
        {{ fmt.num(bids.length) }}
      </ABadge>
      <span v-if="!flat" class="queue__spacer" />
      <AMenu
        :items="sortItems"
        :label="sortLabel"
        :title="sortLabel"
        icon="sort"
        variant="ghost"
        size="md"
        data-test="queue-sort"
        @select="(value) => emit('update:sort', value)"
      />
      <AIconButton
        v-if="canAdd && (flat || !adding)"
        ref="addToggle"
        icon="plus"
        variant="ghost"
        size="md"
        :label="t('queue.addToggle')"
        :title="bids.length ? t('queue.addToggle') : iconTitle(t('queue.addToggle'), 'focusQueue')"
        data-test="queue-add-toggle"
        @click="focusAdd"
      />
    </div>

    <AModal
      v-if="flat"
      :open="canAdd && adding"
      :title="t('queue.addToggle')"
      :close-label="t('tableTools.close')"
      size="sm"
      initial-focus="input"
      @update:open="(on) => (adding = on)"
    >
      <AddQueueBidForm sheet :form-id="formId" @done="adding = false" />
      <template #footer>
        <AButton type="submit" block :form="formId" icon-start="plus" data-test="queue-add-submit">
          {{ t('queue.submit') }}
        </AButton>
      </template>
    </AModal>
    <AddQueueBidForm v-else-if="canAdd && adding" ref="form" @done="closeAdd" />

    <QueueFilterBar v-if="filterShown && !flat" v-model="filter" :counts="counts" />

    <!-- Only this part scrolls: the header, sort and manual entry stay in view. -->
    <div class="queue__scroll" :class="{ 'a-scroll': !flat }" data-test="queue-scroll">
      <AEmptyState
        v-if="bids.length === 0"
        :title="t('queue.emptyTitle')"
        :description="
          twitchConnected ? t('queue.emptyDescriptionTwitch') : t('queue.emptyDescription')
        "
        icon="coins"
        :heading-level="3"
        compact
      />
      <AEmptyState
        v-else-if="filtered.length === 0"
        :title="t('aiCheck.filter.empty')"
        icon="check"
        :heading-level="3"
        compact
        data-test="queue-filter-empty"
      >
        <AButton variant="secondary" size="sm" @click="filter = 'all'">{{
          t('aiCheck.filter.showAll')
        }}</AButton>
      </AEmptyState>
      <ol v-else ref="list" class="queue__list" :aria-label="t('queue.listLabel')">
        <li v-for="bid in visibleBids" :key="bid.id">
          <BidCard
            :bid="bid"
            :readonly="readonly"
            :hide-amounts="hideAmounts"
            :older-rules="isOlder(bid)"
            :compact="flat"
            @split="(b) => emit('split', b)"
          />
        </li>
      </ol>
      <AButton
        v-if="hidden > 0"
        variant="secondary"
        size="sm"
        data-test="queue-more"
        @click="shown += pageSize"
      >
        {{ t('queue.showMore', { count: fmt.num(Math.min(pageSize, hidden)) }) }}
      </AButton>
    </div>
  </section>
</template>

<style scoped>
.queue {
  display: flex;
  flex: 0 1 auto;
  flex-direction: column;
  gap: var(--space-1-5);
  min-height: 0;
  padding: var(--space-1-5) var(--space-4) var(--space-3);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.queue__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  /* The icons at its end line up with the cards; their boxes reach into the padding. */
  margin-inline-end: calc(-1 * var(--space-2));
}

.queue__title {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
}

.queue__spacer {
  flex: 1 1 auto;
}

.queue__scroll {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: var(--space-2-5);
  min-height: 0;
  /* Room for focus rings, and the thin scrollbar sits in the panel's padding like a dialog's. */
  margin: 0 calc(-1 * var(--space-3)) 0 calc(-1 * var(--space-1));
  padding: 0 var(--space-1-5) 0 var(--space-1);
}

/* Touch screens draw the scrollbar over the content: it needs no room, and the cards keep the same
   margin on both sides. */
@media (pointer: coarse) {
  .queue__scroll {
    margin-right: calc(-1 * var(--space-1));
    padding-right: var(--space-1);
  }
}

.queue--flat {
  padding: 0;
  border-radius: 0;
  background: none;
  box-shadow: none;
}

.queue--flat {
  gap: var(--space-2);
}

/* Counts of three digits need a second line at 320 px. */
.queue--flat .queue__head {
  flex-wrap: wrap;
  gap: 0;
  margin-inline-end: 0;
}

.queue__order {
  flex: 1 1 auto;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.queue--flat .queue__scroll {
  margin: 0;
  padding: 0;
}

.queue__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2-5);
  margin: 0;
  padding: 0;
  list-style: none;
}

/* Room for two cards side by side: a phone on its side, a small tablet. */
.queue--flat .queue__list {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 320px), 1fr));
  align-items: start;
  gap: var(--space-2);
}
</style>
