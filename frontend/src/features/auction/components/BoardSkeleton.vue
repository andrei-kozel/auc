<script setup lang="ts">
import { ASkeleton } from '@/shared/ui'

/**
 * The board before its data is here (UX-25): the same blocks in the same places, about as tall
 * as the real ones, so that nothing the eye or a finger has found moves away when they come.
 */
defineProps<{
  label: string
  /** The phone layout: header, timer, tabs, cards. */
  compact?: boolean
  /** The page has its own first line already (a moderator's way back). */
  headless?: boolean
}>()
</script>

<template>
  <section
    class="board-skeleton"
    :class="{ 'board-skeleton--compact': compact }"
    :aria-label="label"
    aria-busy="true"
  >
    <template v-if="compact">
      <ASkeleton v-if="!headless" shape="block" height="44px" />
      <ASkeleton shape="block" height="64px" />
      <ASkeleton shape="block" height="36px" />
      <ASkeleton shape="block" height="44px" />
      <ASkeleton v-for="n in 3" :key="n" shape="block" height="132px" />
    </template>
    <ASkeleton v-else-if="!headless" shape="block" height="44px" />
    <div v-if="!compact" class="board-skeleton__columns">
      <div class="board-skeleton__card">
        <ASkeleton v-for="n in 8" :key="n" shape="block" height="46px" />
      </div>
      <div class="board-skeleton__card">
        <ASkeleton shape="block" height="202px" />
        <ASkeleton v-for="n in 2" :key="n" shape="block" height="170px" />
      </div>
    </div>
  </section>
</template>

<style scoped>
.board-skeleton {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: var(--space-3);
}

.board-skeleton__card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.board-skeleton--compact {
  gap: var(--space-2);
}

.board-skeleton__card {
  padding: var(--space-3-5) var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
}

/* As the board's own columns (WideBoard). */
.board-skeleton__columns {
  display: grid;
  grid-template-columns: minmax(0, 1fr) clamp(360px, 23vw, 460px);
  gap: var(--space-3);
}

@media (max-width: 1159px) {
  .board-skeleton__columns {
    grid-template-columns: minmax(0, 1fr) 320px;
  }
}
</style>
