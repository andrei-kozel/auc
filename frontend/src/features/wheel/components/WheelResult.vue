<script lang="ts">
import type { GameFormat, Seal } from '@/shared/api/contract'
import type { WayOut } from './SpinButton.vue'

/** What the page knows about the result on show; the dialog (`WinnerReveal`) takes the same. */
export interface WheelWinner {
  source: 'auction' | 'own'
  name: string
  weight: number
  total: number
  hidden: boolean
  canConfirm: boolean
  stale: boolean
  ended: boolean
  respinBlocked: boolean
  respinBusy: boolean
  game?: { format: GameFormat; rounds: number }
  waiting: number
}
</script>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AIcon, AIconButton } from '@/shared/ui'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { percentOf } from '../model'

/**
 * The result in the phone's bar (WH-01), over the lowest edge of the wheel, so the winning slice
 * stays in view: the winner, its chance and points, and what to do with it. The rest of the facts
 * are behind "Details".
 */
const props = defineProps<{
  winner: WheelWinner
  /** Why the wheel cannot spin again now, and what helps. */
  reason?: string
  reasonId?: string
  way?: WayOut
  /** The result can be checked: its seal. */
  checked?: Seal
}>()
const emit = defineEmits<{
  respin: []
  confirm: []
  close: []
  details: []
  history: []
  way: [id: string]
}>()

const { t } = useI18n()
const fmt = useFormat()

/** The main button: the way out of what blocks this result, else what the spin was for. */
const main = computed(() => {
  const { source, stale, ended, waiting } = props.winner
  if (ended) return 'history'
  if (props.way && (waiting > 0 || stale)) return 'way'
  return source === 'auction' && !stale ? 'confirm' : 'respin'
})
const meta = computed(() => {
  const { hidden, weight, total } = props.winner
  const chance = hidden ? maskedAmount : `${fmt.pct(percentOf(weight, total))}%`
  return {
    chance: t('wheelGame.bar.chance', { chance }),
    points: hidden ? undefined : t('wheel.points', { amount: fmt.num(weight) }),
  }
})
const note = computed(() => {
  if (props.winner.ended) return t('winner.ended')
  return [props.winner.stale ? t('winner.stale') : '', props.reason ?? ''].filter(Boolean).join(' ')
})
const respinText = computed(() =>
  props.winner.game ? t('wheelGame.playAgain') : t('wheelGame.bar.respin'),
)

const name = ref<HTMLElement>()
/** The winner takes the focus, where a stray key does nothing. */
function focus() {
  name.value?.focus({ preventScroll: true })
}
defineExpose({ focus })
</script>

<template>
  <div class="result" data-test="wheel-result">
    <AIconButton
      v-if="main !== 'respin' && main !== 'history'"
      icon="x"
      variant="ghost"
      class="result__close"
      :label="t('wheelGame.bar.hideResult')"
      data-test="wheel-winner-close"
      @click="emit('close')"
    />
    <p
      ref="name"
      class="result__name"
      :class="{ 'result__name--long': winner.name.length > 28 }"
      tabindex="-1"
      data-test="wheel-winner-name"
    >
      {{ winner.name || '—' }}
    </p>
    <p class="result__meta a-num">
      <span data-test="wheel-winner-chance">{{ meta.chance }}</span>
      <span v-if="meta.points" data-test="wheel-winner-points"> · {{ meta.points }}</span>
    </p>
    <p
      v-if="note"
      :id="reasonId"
      class="result__note"
      :class="{ 'result__note--done': winner.ended }"
      data-test="wheel-winner-note"
    >
      {{ note }}
    </p>
    <div class="result__links">
      <template v-if="checked">
        <AIcon name="shield" :size="16" />
        <a
          :href="`/tickets/${checked.id}`"
          target="_blank"
          rel="noopener"
          class="result__link"
          :aria-label="t('wheelGame.seal.checkLabel')"
          data-test="seal-check"
          >{{ t('wheelGame.seal.check') }}</a
        >
        <span aria-hidden="true">·</span>
      </template>
      <button
        type="button"
        class="result__link"
        aria-haspopup="dialog"
        data-test="wheel-details"
        @click="emit('details')"
      >
        {{ t('wheelGame.bar.details') }}
      </button>
    </div>
    <AButtonRow class="result__row">
      <!-- With bids to place there is one thing to do. -->
      <AButton
        v-if="main !== 'confirm' && !(main === 'way' && !winner.stale)"
        variant="secondary"
        size="lg"
        class="result__second"
        data-test="wheel-winner-close"
        @click="emit('close')"
      >
        {{ t('wheel.close') }}
      </AButton>
      <AButton
        v-else-if="main === 'confirm'"
        variant="secondary"
        size="lg"
        class="result__second"
        :soft-disabled="winner.respinBlocked"
        :loading="winner.respinBusy"
        :aria-describedby="winner.respinBlocked ? reasonId : undefined"
        data-test="wheel-respin"
        @click="emit('respin')"
      >
        {{ respinText }}
      </AButton>

      <AButton
        v-if="main === 'confirm'"
        size="lg"
        icon-start="flag"
        class="result__main"
        :soft-disabled="!winner.canConfirm"
        :aria-label="t('winner.confirm')"
        data-testid="truncation-check"
        data-test="wheel-confirm"
        @click="emit('confirm')"
      >
        {{ t('wheelGame.bar.confirm') }}
      </AButton>
      <AButton
        v-else-if="main === 'way' && way"
        size="lg"
        class="result__main"
        :icon-start="way.icon"
        :loading="way.busy"
        :aria-describedby="reasonId"
        :data-test="way.test"
        @click="emit('way', way.id)"
      >
        {{ way.label }}
      </AButton>
      <AButton
        v-else-if="main === 'history'"
        size="lg"
        icon-start="clock"
        class="result__main"
        data-test="wheel-history"
        @click="emit('history')"
      >
        {{ t('wheel.openHistory') }}
      </AButton>
      <AButton
        v-else
        size="lg"
        icon-start="refresh"
        class="result__main"
        :soft-disabled="winner.respinBlocked"
        :loading="winner.respinBusy"
        :aria-describedby="winner.respinBlocked ? reasonId : undefined"
        data-test="wheel-respin"
        @click="emit('respin')"
      >
        {{ respinText }}
      </AButton>
    </AButtonRow>
  </div>
</template>

<style scoped>
.result {
  display: flex;
  position: relative;
  flex-direction: column;
  align-items: center;
  text-align: center;
  animation: result-in var(--duration-base) var(--ease-standard);
}

.result__close {
  position: absolute;
  top: calc(-1 * var(--space-2));
  right: calc(-1 * var(--space-1));
}

.result__name {
  max-width: 100%;
  max-height: calc(3 * var(--line-height-tight) * 1em + 2 * var(--space-1));
  overflow: hidden auto;
  /* Room for the tails of "g" and "y", which reach below so tight a line. */
  margin-block: calc(-1 * var(--space-1));
  padding: var(--space-1) var(--space-10);
  font-family: var(--font-display);
  font-size: var(--font-size-5xl);
  font-weight: var(--font-weight-semibold);
  line-height: var(--line-height-tight);
  overflow-wrap: anywhere;
}

.result__name--long {
  font-size: var(--font-size-2xl);
}

.result__name:focus {
  outline: none;
}

.result__meta,
.result__links {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.result__meta {
  position: relative;
  margin-top: var(--space-1);
}

.result__note {
  margin-top: var(--space-1-5);
  padding: var(--space-1-5) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--color-warning-soft);
  font-size: var(--font-size-md);
}

.result__note--done {
  background: none;
  color: var(--color-success);
  font-weight: var(--font-weight-medium);
}

.result__links {
  display: flex;
  align-items: center;
  gap: var(--space-1-5);
}

/* The height of a finger; the text sits in the middle. */
.result__link {
  display: inline-flex;
  align-items: center;
  min-width: var(--touch-target-min);
  justify-content: center;
  height: var(--touch-target-min);
  padding: 0;
  border: 0;
  background: none;
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
  text-decoration: underline;
}

/*
 * The buttons come where the finger was a moment ago, waiting for the wheel: for the first moment
 * a tap does nothing, so it cannot spin the result away.
 */
.result__row {
  width: 100%;
  animation: result-guard 1ms 400ms backwards;
}

.result__second,
.result__main {
  min-width: 0;
  padding-inline: var(--space-2);
  font-size: var(--font-size-base);
}

.result__second {
  flex: 1 1 auto;
}

.result__main {
  flex: 1.5 1 auto;
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-semibold);
}

@keyframes result-in {
  from {
    opacity: 0;
    transform: translateY(var(--space-3));
  }
}

@keyframes result-guard {
  from,
  to {
    pointer-events: none;
  }
}
</style>
