<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AIcon } from '@/shared/ui'
import type { WheelGame } from '@/shared/api/contract'
import type { WheelOptions } from '../useWheelOptions'
import FormatPicker from './FormatPicker.vue'
import GameNotes from './GameNotes.vue'

/**
 * Above the wheel on a wide screen (M7, m7-wheels-design §7): how to play next, and while a game
 * is on which round it is and the controls that are not the next round itself. What the last round
 * changed is in the line above the wheel (WheelLine).
 */
const props = defineProps<{
  options: WheelOptions
  /** The game as it may be shown now; none when the wheel is not in a game. */
  game: WheelGame | null
  over: boolean
  /** The lots changed under the game: it cannot go on. */
  stale: boolean
  /** "Round 2 of 4 · 4 left". */
  round: string
  /** Bids that wait for the end of the game (auction wheel). */
  waiting: number
  /** This tab plays the next rounds by itself. */
  auto: boolean
  own: boolean
  /** The choice cannot change now (the wheel turns, the auction has ended). */
  locked: boolean
  givingUp: boolean
}>()
const emit = defineEmits<{
  change: [patch: Partial<WheelOptions>]
  toggleAuto: []
  giveUp: []
  showAll: []
}>()

const { t } = useI18n()

const running = computed(() => !!props.game && !props.over)
</script>

<template>
  <section class="game" :aria-label="t('wheelGame.format.label')" data-test="wheel-game">
    <template v-if="game">
      <div class="game__row">
        <p class="game__name">{{ t(`wheelGame.format.${game.format}`) }}</p>
        <p class="game__round a-num" data-test="game-round">
          {{ round }}
        </p>
        <AButtonRow stack align="end" class="game__actions">
          <AButton
            v-if="running && !stale"
            size="sm"
            variant="secondary"
            :icon-start="auto ? 'pause' : 'play'"
            data-test="game-auto"
            @click="emit('toggleAuto')"
          >
            {{ auto ? t('wheelGame.autoPause') : t('wheelGame.autoPlay') }}
          </AButton>
          <AButton
            v-if="running"
            size="sm"
            variant="ghost"
            :loading="givingUp"
            data-test="game-give-up"
            @click="emit('giveUp')"
          >
            {{ t('wheelGame.giveUp') }}
          </AButton>
          <AButton
            v-else
            size="sm"
            variant="secondary"
            data-test="game-show-all"
            @click="emit('showAll')"
          >
            {{ t('wheelGame.showAll') }}
          </AButton>
        </AButtonRow>
      </div>
      <p v-if="stale" class="game__stale" role="status" data-test="game-stale">
        <AIcon name="alert-triangle" :size="16" />
        {{ own ? t('wheelGame.staleOwn') : t('wheelGame.stale') }}
      </p>
      <GameNotes :game="game" :waiting="running ? waiting : 0" />
    </template>

    <!-- A finished game stays in view; the next one is chosen under its wheel (WheelView). -->
    <FormatPicker v-else :options="options" :locked="locked" @change="emit('change', $event)" />
  </section>
</template>

<style scoped>
.game {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  width: 100%;
}

.game__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-4);
}

.game__name {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.game__round {
  color: var(--color-text-2);
}

/* The rest of the line; a line of its own where that is too little. */
.game__actions {
  flex: 1 1 260px;
}

.game__stale {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--color-warning-soft);
}
</style>
