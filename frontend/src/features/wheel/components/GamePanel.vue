<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AIcon, AModal } from '@/shared/ui'
import type { WheelGame } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import type { WheelOptions } from '../useWheelOptions'
import FormatPicker from './FormatPicker.vue'

/**
 * Above the wheel (M7, m7-wheels-design §7): how to play next, and while a game is on which
 * round it is, what the last one changed, and the controls that are not the next round itself.
 */
const props = defineProps<{
  options: WheelOptions
  /** The game as it may be shown now; none when the wheel is not in a game. */
  game: WheelGame | null
  over: boolean
  /** The lots changed under the game: it cannot go on. */
  stale: boolean
  /** What the last round changed ("Dune dropped out"); empty while a wheel turns. */
  result: string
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
const fmt = useFormat()

const running = computed(() => !!props.game && !props.over)
/** The round that turns, or the last one played; the first before it is spun. */
const round = computed(() => {
  const game = props.game
  if (!game) return ''
  const n = props.result ? game.round : game.round + 1
  return t('wheelGame.round', {
    round: fmt.num(Math.min(Math.max(1, n), game.rounds)),
    rounds: fmt.num(game.rounds),
  })
})

const asking = ref(false)

function giveUp() {
  asking.value = false
  emit('giveUp')
}
</script>

<template>
  <section class="game" :aria-label="t('wheelGame.format.label')" data-test="wheel-game">
    <template v-if="game">
      <div class="game__row">
        <p class="game__name">{{ t(`wheelGame.format.${game.format}`) }}</p>
        <p class="game__round a-num" data-test="game-round">
          {{ round }} · {{ t('wheelGame.left', { n: fmt.num(game.left.length) }) }}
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
            @click="asking = true"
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
      <!-- Keeps its line while a wheel turns, so the wheel does not move. -->
      <p v-else class="game__result a-num" data-test="game-result">{{ result }}</p>
      <p v-if="game.opened > 0" class="game__note a-num" data-test="game-opened">
        {{ t('wheelGame.opened', { n: fmt.num(game.opened) }, game.opened) }}
      </p>
      <p v-if="running && waiting > 0" class="game__note a-num" data-test="game-queued">
        {{ t('wheelGame.queued', { n: fmt.num(waiting) }, waiting) }}
      </p>
    </template>

    <!-- A finished game stays in view; the next one is chosen under its wheel (WheelView). -->
    <FormatPicker v-else :options="options" :locked="locked" @change="emit('change', $event)" />

    <AModal
      v-model:open="asking"
      :title="t('wheelGame.giveUpTitle')"
      :description="t('wheelGame.giveUpBody')"
      :close-label="t('wheel.close')"
      icon="flag"
      icon-tone="warning"
      initial-focus="[data-test='game-keep']"
    >
      <template #footer="{ close }">
        <AButtonRow stack align="end">
          <AButton variant="secondary" data-test="game-keep" @click="close">
            {{ t('wheelGame.keepPlaying') }}
          </AButton>
          <AButton variant="danger-solid" data-test="game-give-up-confirm" @click="giveUp">
            {{ t('wheelGame.giveUpConfirm') }}
          </AButton>
        </AButtonRow>
      </template>
    </AModal>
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

.game__result {
  min-height: 1.5em;
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

/* A lot's name takes two lines on a phone: room for them before the wheel stops. */
@media (max-width: 640px) {
  .game__result {
    min-height: 3em;
  }
}

.game__stale {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--color-warning-soft);
}

.game__note {
  max-width: 75ch;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}
</style>
