<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AInput, AModal } from '@/shared/ui'
import type { Lot } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { matchesSearch } from '@/features/auction/derive'

/**
 * "Place in lot…" on a phone (M4-08): a sheet with a search (name or #number) and one large
 * button per lot. Replaces dragging, which a phone does not have.
 */
const props = defineProps<{ title: string; lots: Lot[]; hideAmounts: boolean }>()
const emit = defineEmits<{ place: [lotId: string] }>()
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
const fmt = useFormat()
const search = ref('')

watch(open, (isOpen) => {
  if (isOpen) search.value = ''
})

const shown = computed(() =>
  search.value.trim() ? props.lots.filter((lot) => matchesSearch(lot, search.value)) : props.lots,
)

function pick(lotId: string) {
  open.value = false
  emit('place', lotId)
}
</script>

<template>
  <AModal v-model:open="open" :title="title" :close-label="t('moderating.close')" size="sm">
    <div class="picker" data-test="lot-picker">
      <AInput
        v-model="search"
        type="search"
        variant="search"
        icon-start="search"
        :label="t('queue.placeSearch')"
        hide-label
        :placeholder="t('lotsPanel.searchPlaceholder')"
        enterkeyhint="search"
        data-test="lot-picker-search"
      />
      <ul v-if="shown.length" class="picker__list">
        <li v-for="lot in shown" :key="lot.id">
          <button
            type="button"
            class="picker__lot"
            :data-test="`lot-picker-${lot.number}`"
            @click="pick(lot.id)"
          >
            <span class="picker__number a-num">#{{ lot.number }}</span>
            <span class="picker__name">{{ lot.name }}</span>
            <span class="picker__total a-num" :class="{ 'a-hidden-amount': hideAmounts }">
              {{ fmt.amount(lot.total, hideAmounts) }}
            </span>
          </button>
        </li>
      </ul>
      <p v-else class="picker__empty">
        {{ lots.length ? t('lots.noMatchesDescription') : t('queue.noLots') }}
      </p>
    </div>
  </AModal>
</template>

<style scoped>
.picker {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.picker__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin: 0;
  padding: 0;
  list-style: none;
}

.picker__lot {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  min-height: var(--control-height-md);
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-inner);
  background: var(--color-surface-2);
  color: var(--color-text);
  font: inherit;
  text-align: start;
}

.picker__lot:hover {
  background: var(--color-surface-3);
}

.picker__number {
  flex: none;
  color: var(--color-text-2);
}

.picker__name {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
}

.picker__total {
  flex: none;
  font-weight: var(--font-weight-medium);
}

.picker__empty {
  color: var(--color-text-2);
}
</style>
