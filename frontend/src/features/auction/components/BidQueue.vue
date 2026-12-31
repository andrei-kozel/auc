<script setup lang="ts">
import { useIntegrationsStore } from '@/features/integrations/store'
import { computed, nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABadge, AButton, AEmptyState, ASelect, useFocusRecovery } from '@/shared/ui'
import type { Bid } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import BidCard from './BidCard.vue'
import AddQueueBidForm from './AddQueueBidForm.vue'
import QueueFilterBar from './QueueFilterBar.vue'
import { useCapabilities } from '../useCapabilities'
import { useQueueFilter } from '../useQueueFilter'
import { useOlderRules } from '@/features/ai/useOlderRules'

/** "Incoming bids" (design 1): the pending queue in the chosen order, plus manual entry. */
const props = defineProps<{
  bids: Bid[]
  sort: string
  readonly: boolean
  hideAmounts: boolean
}>()
const emit = defineEmits<{ 'update:sort': [value: string]; split: [bid: Bid] }>()

const { t } = useI18n()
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
const addToggle = ref<InstanceType<typeof AButton>>()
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

const sortOptions = computed(() => [
  { value: 'oldest', label: t('queue.sortOldest') },
  { value: 'newest', label: t('queue.sortNewest') },
  { value: 'lowest', label: t('queue.sortLowest') },
  { value: 'highest', label: t('queue.sortHighest') },
])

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
    const first = list.value?.querySelector<HTMLElement>('li button:not([disabled])')
    ;(first ?? heading.value)?.focus()
    heading.value?.scrollIntoView?.({ block: 'nearest' })
  })
}

defineExpose({ focusAdd, focusQueue })

/** Twitch connected: the empty queue no longer promises channel points "with integrations". */
const integrations = useIntegrationsStore()
const twitchConnected = computed(() => integrations.connected)
</script>

<template>
  <section class="queue" :aria-labelledby="'queue-title'" data-test="bid-queue">
    <div class="queue__head">
      <h2 id="queue-title" ref="heading" class="queue__title" tabindex="-1">
        {{ t('queue.title') }}
      </h2>
      <ABadge
        tone="accent"
        variant="solid"
        size="sm"
        numeric
        :aria-label="t('queue.count', { count: bids.length })"
      >
        {{ fmt.num(bids.length) }}
      </ABadge>
      <span class="queue__spacer" />
      <div class="queue__sort">
        <ASelect
          :model-value="props.sort"
          :options="sortOptions"
          :label="t('queue.sortLabel')"
          hide-label
          size="sm"
          data-test="queue-sort"
          @update:model-value="(value) => value && emit('update:sort', value)"
        />
      </div>
    </div>

    <template v-if="canAdd">
      <AButton
        v-if="!adding"
        ref="addToggle"
        variant="ghost"
        size="sm"
        icon-start="plus"
        data-test="queue-add-toggle"
        @click="focusAdd"
      >
        {{ t('queue.addToggle') }}
      </AButton>
      <AddQueueBidForm v-else ref="form" @done="closeAdd" />
    </template>

    <QueueFilterBar v-if="filterShown" v-model="filter" :counts="counts" />

    <!-- Only this part scrolls: the header, sort and manual entry stay in view. -->
    <div class="queue__scroll a-scroll" data-test="queue-scroll">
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
  gap: var(--space-2-5);
  min-height: 0;
  padding: var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.queue__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.queue__title {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
}

.queue__spacer {
  flex: 1 1 auto;
}

.queue__sort {
  width: 172px;
  flex: 0 0 auto;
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

.queue__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2-5);
  margin: 0;
  padding: 0;
  list-style: none;
}
</style>
