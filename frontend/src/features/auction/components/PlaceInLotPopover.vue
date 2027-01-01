<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AInput, APopover } from '@/shared/ui'
import type { Bid } from '@/shared/api/contract'
import { useAuctionStore } from '../store'
import { useFormat } from '@/shared/i18n/format'
import { matchesSearch } from '../derive'

/**
 * Keyboard alternative to dragging a queued bid onto a lot (M1-05 accessibility). Stands over the
 * lots, so the bid and the timer stay in view (DT-14).
 */
const props = defineProps<{
  bid: Bid
  busy?: boolean
  hideAmounts?: boolean
  /** The card's main step: the viewer may not make lots. */
  primary?: boolean
}>()
const emit = defineEmits<{ place: [lotId: string] }>()

const { t } = useI18n()
const fmt = useFormat()
const open = ref(false)
const query = ref('')

const store = useAuctionStore()
// Lots are read only while the menu is open, so a closed menu never re-renders on lot changes.
const matches = computed(() =>
  open.value ? store.orderedLots.filter((lot) => matchesSearch(lot, query.value)).slice(0, 50) : [],
)
// A bid without an amount (no View amounts, m4-design §6.3) reads as hidden, never as 0.
const label = computed(() =>
  props.hideAmounts || props.bid.amount === undefined
    ? t('queue.placeLabelHidden', { nickname: props.bid.nickname })
    : t('queue.placeLabel', {
        amount: fmt.num(props.bid.amount),
        nickname: props.bid.nickname,
      }),
)

watch(open, (isOpen) => {
  if (isOpen) query.value = ''
})

function place(lotId: string, close: () => void) {
  close()
  emit('place', lotId)
}
</script>

<template>
  <APopover v-model:open="open" :label="label" :width="280" beside=".bid-card">
    <template #trigger="{ toggle, triggerProps }">
      <AButton
        :variant="primary ? 'primary' : 'secondary'"
        size="sm"
        icon-start="arrow-right"
        v-bind="triggerProps"
        :soft-disabled="busy"
        data-test="bid-place"
        @click="toggle"
      >
        {{ t('queue.placeIn') }}
      </AButton>
    </template>
    <template #default="{ close }">
      <div class="place">
        <AInput
          v-model="query"
          :label="t('queue.placeSearch')"
          type="search"
          size="sm"
          icon-start="search"
        />
        <ul v-if="matches.length" class="place__list" :aria-label="t('lots.title')">
          <li v-for="lot in matches" :key="lot.id">
            <button
              type="button"
              class="place__item"
              data-test="bid-place-option"
              @click="place(lot.id, close)"
            >
              <span class="place__number a-lot-number">#{{ lot.number }}</span>
              <span class="place__name">{{ lot.name }}</span>
            </button>
          </li>
        </ul>
        <p v-else class="place__none">{{ t('queue.noLots') }}</p>
      </div>
    </template>
  </APopover>
</template>

<style scoped>
.place {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.place__list {
  display: flex;
  flex-direction: column;
  max-height: 260px;
  margin: 0;
  padding: 0;
  position: relative;
  overflow-y: auto;
  list-style: none;
}

.place__item {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  min-height: var(--control-height-sm);
  padding: 0 var(--space-2);
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text);
  text-align: left;
  cursor: pointer;
}

.place__item:hover {
  background: var(--color-surface-2);
}

.place__number {
  flex: 0 0 auto;
  color: var(--color-text-2);
  font-weight: var(--font-weight-medium);
}

.place__name {
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.place__none {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}
</style>
