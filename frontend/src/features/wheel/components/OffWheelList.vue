<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { AButton } from '@/shared/ui'
import type { Lot } from '@/shared/api/contract'

/** Lots taken off the auction wheel (M7): they stay in the auction and can be put back. */
defineProps<{
  lots: readonly Lot[]
  /** A game is on: its lots cannot change. */
  locked: boolean
}>()
const emit = defineEmits<{ putBack: [lotId: string] }>()

const { t } = useI18n()
</script>

<template>
  <section class="off" aria-labelledby="off-wheel-title" data-test="off-wheel">
    <h2 id="off-wheel-title" class="off__title">{{ t('wheelGame.offTitle') }}</h2>
    <p id="off-wheel-hint" class="off__hint">
      {{ locked ? t('wheelGame.offLocked') : t('wheelGame.offHint') }}
    </p>
    <ul class="off__list">
      <li v-for="lot in lots" :key="lot.id" class="off__row">
        <span class="off__name">{{ lot.name }}</span>
        <AButton
          size="sm"
          variant="secondary"
          :soft-disabled="locked"
          :aria-label="t('wheelGame.putBackLot', { name: lot.name })"
          :aria-describedby="locked ? 'off-wheel-hint' : undefined"
          data-test="wheel-put-back"
          :data-wheel-lot="lot.id"
          @click="emit('putBack', lot.id)"
        >
          {{ t('wheelGame.putBack') }}
        </AButton>
      </li>
    </ul>
  </section>
</template>

<style scoped>
.off {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-4);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.off__title {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
}

.off__hint {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.off__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  max-height: 320px;
  margin: 0;
  padding: 0;
  position: relative;
  overflow-y: auto;
  list-style: none;
}

.off__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}

.off__name {
  min-width: 0;
  overflow: hidden;
  font-weight: var(--font-weight-medium);
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
