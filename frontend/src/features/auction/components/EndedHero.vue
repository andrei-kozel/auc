<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AIcon } from '@/shared/ui'
import type { Winner } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { pickedByWheel } from '@/shared/lib/winnerMethod'
import { winnerChances } from '@/features/history/winnerFacts'

/**
 * The auction is over (PG-10): the winner's lot in large type with its points and chance, one of
 * the product's bright moments, then what to do next (slot). The numbers follow Hide amounts.
 */
const props = defineProps<{
  winner: Winner | undefined
  hideAmounts: boolean
  showChances: boolean
  /** What the board can still do, in a quiet line. */
  note: string
}>()

const { t } = useI18n()
const fmt = useFormat()

const facts = computed(() => {
  const winner = props.winner
  if (!winner?.lotName) return ''
  const chance = winnerChances(winner)
  return [
    props.hideAmounts ? '' : t('ended.points', { amount: fmt.num(winner.total) }),
    !props.hideAmounts && props.showChances && chance
      ? t('ended.chance', { chance: fmt.pct(chance.chance) })
      : '',
    pickedByWheel(winner.method) ? t(`ended.how.${winner.method}`) : '',
  ]
    .filter(Boolean)
    .join(' · ')
})
</script>

<template>
  <section class="ended" :class="{ 'ended--won': winner?.lotName }" :aria-label="t('ended.title')">
    <div class="ended__result" role="status">
      <template v-if="winner?.lotName">
        <p class="ended__label">
          <AIcon name="trophy" :size="18" />
          {{ t('ended.winner') }}
        </p>
        <h2 class="ended__name" data-testid="truncation-check" data-test="ended-winner">
          {{ winner.lotName }}
        </h2>
        <p v-if="facts" class="ended__facts a-num" data-test="ended-facts">{{ facts }}</p>
      </template>
      <h2 v-else class="ended__name ended__name--none">{{ t('ended.noWinner') }}</h2>
      <p class="ended__note">{{ note }}</p>
    </div>
    <div v-if="$slots.default" class="ended__actions"><slot /></div>
  </section>
</template>

<style scoped>
.ended {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-4) var(--space-6);
  padding: var(--space-4);
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
}

.ended--won {
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
}

.ended__result {
  display: flex;
  flex: 1 1 300px;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.ended__label {
  display: flex;
  align-items: center;
  gap: var(--space-1-5);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

.ended__name {
  font-size: var(--font-size-7xl);
  font-weight: var(--font-weight-medium);
  line-height: var(--line-height-tight);
  overflow-wrap: anywhere;
}

.ended__name--none {
  font-size: var(--font-size-3xl);
}

.ended__facts {
  font-size: var(--font-size-xl);
}

.ended__note {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

/* The row inside measures itself, so it needs a width from here. */
.ended__actions {
  flex: 0 1 360px;
  min-width: 0;
}

@media (max-width: 640px) {
  .ended__actions {
    flex: 1 1 100%;
  }
}
</style>
