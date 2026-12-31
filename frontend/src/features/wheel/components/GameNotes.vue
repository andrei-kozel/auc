<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { WheelGame } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'

/** What else there is to know about a game: lots that left at its start, bids that wait. */
defineProps<{
  game: WheelGame
  /** Bids that wait for the end of the game. */
  waiting: number
}>()

const { t } = useI18n()
const fmt = useFormat()
</script>

<template>
  <p v-if="game.opened > 0" class="note a-num" data-test="game-opened">
    {{ t('wheelGame.opened', { n: fmt.num(game.opened) }, game.opened) }}
  </p>
  <p v-if="waiting > 0" class="note a-num" data-test="game-queued">
    {{ t('wheelGame.queued', { n: fmt.num(waiting) }, waiting) }}
  </p>
</template>

<style scoped>
.note {
  max-width: 75ch;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}
</style>
