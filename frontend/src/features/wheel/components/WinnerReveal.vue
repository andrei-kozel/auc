<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AModal } from '@/shared/ui'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import type { GameFormat } from '@/shared/api/contract'
import { percentOf } from '../model'

/**
 * The result of a spin as a dialog over the wheel (design "3 · Wheel", winner card): the
 * winner, its chance, points and spin number, the chance of any lot at or below it (SPEC
 * "interesting facts"), then Confirm (auction wheel) or Spin again. Closing it keeps the
 * result on the page (highlighted lot, header button to reopen).
 */
const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{
  source: 'auction' | 'own'
  name: string
  weight: number
  total: number
  atOrBelow: number
  /** Auction spins: the spin number shown as "Spin #n". */
  seq?: number
  durationMs: number
  /** Hide amounts: chances and points reveal the standings, so they are masked. */
  hidden?: boolean
  /** Auction: the spin can be confirmed (lots unchanged, auction live). */
  canConfirm?: boolean
  /** Auction: lots changed since the spin. */
  stale?: boolean
  /** Auction: ended with this winner. */
  ended?: boolean
  /** Why spinning again is not possible now (the reason is shown on the page). */
  respinBlocked?: boolean
  respinBusy?: boolean
  /** The next spin starts a game: another name for the button. */
  respinLabel?: string
  /** The result ended a game: its format and how many rounds were played. */
  game?: { format: GameFormat; rounds: number }
  /** Auction: bids to place or refund before this winner can be confirmed. */
  waiting?: number
}>()
const emit = defineEmits<{ respin: []; confirm: []; history: []; goToQueue: [] }>()

const { t } = useI18n()
const fmt = useFormat()

const chance = computed(() =>
  props.hidden ? maskedAmount : `${fmt.pct(percentOf(props.weight, props.total))}%`,
)
const atOrBelowChance = computed(() =>
  props.hidden ? maskedAmount : `${fmt.pct(percentOf(props.atOrBelow, props.total))}%`,
)
const title = computed(() => {
  if (props.game)
    return t(`wheelGame.eyebrow.${props.game.format === 'battle' ? 'battle' : 'dropout'}`)
  return props.source === 'auction' ? t('winner.eyebrowAuction') : t('winner.eyebrowOwn')
})
/** An auction's spin asks for its winner to be confirmed. */
const confirms = computed(() => props.source === 'auction' && !props.stale)
const spunFor = computed(() =>
  props.game
    ? t('wheelGame.playedRounds', { n: fmt.num(props.game.rounds) }, props.game.rounds)
    : t('winner.spunFor', { n: fmt.num(Math.round(props.durationMs / 1000)) }),
)
/**
 * Never "Spin again" or "Play again": the dialog opens by itself, and a key pressed at that moment
 * must not lose the result. The winner's name takes the focus, where a stray key does nothing.
 */
const initialFocus = computed(() =>
  props.ended ? '[data-test="wheel-winner-close"]' : '[data-test="wheel-winner-name"]',
)

function respin() {
  open.value = false
  emit('respin')
}

function goToQueue() {
  open.value = false
  emit('goToQueue')
}

function confirm() {
  if (!props.canConfirm) return
  open.value = false
  emit('confirm')
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="title"
    :close-label="t('wheel.close')"
    icon="trophy"
    :initial-focus="initialFocus"
  >
    <div class="winner" data-test="wheel-winner">
      <p id="wheel-winner-name" class="winner__name" tabindex="-1" data-test="wheel-winner-name">
        {{ name || '—' }}
      </p>
      <ul class="winner__chips">
        <li class="winner__chip">
          <span class="a-num" data-test="wheel-winner-chance">{{ chance }}</span>
          {{ t('winner.chanceChip') }}
        </li>
        <li v-if="!hidden" class="winner__chip a-num" data-test="wheel-winner-points">
          {{ t('wheel.points', { amount: fmt.num(weight) }) }}
        </li>
        <li v-if="seq !== undefined" class="winner__chip a-num">
          {{ t('winner.spinNumber', { n: fmt.num(seq) }) }}
        </li>
      </ul>
      <p class="winner__fact">
        <span class="a-num" data-test="wheel-winner-at-or-below">{{ atOrBelowChance }}</span>
        {{ t('winner.atOrBelowHint') }}
      </p>
      <p v-if="ended" class="winner__note winner__note--done" role="status">
        {{ t('winner.ended') }}
      </p>
      <p
        v-else-if="stale"
        class="winner__note winner__note--warning"
        data-test="wheel-winner-stale"
      >
        {{ t('winner.stale') }}
      </p>
      <div
        v-else-if="waiting"
        class="winner__note winner__note--warning winner__queue"
        data-test="wheel-winner-waiting"
      >
        <p>{{ t('wheelGame.waitingAfter', { n: fmt.num(waiting) }, waiting) }}</p>
        <AButton variant="secondary" size="sm" @click="goToQueue">
          {{ t('wheel.goToQueue') }}
        </AButton>
      </div>
      <p v-else class="winner__note">
        {{ spunFor }}
        {{ source === 'own' ? t('winner.ownNote') : t('winner.confirmNote') }}
      </p>
    </div>

    <template #footer="{ close }">
      <AButtonRow stack align="end">
        <template v-if="ended">
          <AButton variant="secondary" icon-start="clock" @click="emit('history')">
            {{ t('wheel.openHistory') }}
          </AButton>
          <AButton data-test="wheel-winner-close" @click="close">{{ t('wheel.close') }}</AButton>
        </template>
        <template v-else>
          <AButton
            v-if="!confirms"
            variant="secondary"
            data-test="wheel-winner-close"
            @click="close"
          >
            {{ t('wheel.close') }}
          </AButton>
          <AButton
            :variant="confirms ? 'secondary' : 'primary'"
            icon-start="refresh"
            :soft-disabled="respinBlocked"
            :loading="respinBusy"
            data-test="wheel-respin"
            @click="!respinBlocked && respin()"
          >
            {{ respinLabel ?? t('winner.respin') }}
          </AButton>
          <!-- What the spin was for: the main button, whatever else can be done. -->
          <AButton
            v-if="confirms"
            icon-start="flag"
            :soft-disabled="!canConfirm"
            data-test="wheel-confirm"
            @click="confirm"
          >
            {{ t('winner.confirm') }}
          </AButton>
        </template>
      </AButtonRow>
    </template>
  </AModal>
</template>

<style scoped>
.winner {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3-5);
  text-align: center;
  animation: winner-pop 0.45s cubic-bezier(0.2, 0.9, 0.3, 1.2);
}

.winner__name {
  font-family: var(--font-display);
  font-size: var(--font-size-9xl);
  font-weight: var(--font-weight-semibold);
  line-height: var(--line-height-heading);
  overflow-wrap: anywhere;
}

.winner__name:focus {
  outline: none;
}

.winner__chips {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.winner__chip {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  height: 32px;
  padding: 0 var(--space-3);
  border-radius: var(--radius-pill);
  background: var(--color-surface-2);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.winner__fact,
.winner__note {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.winner__fact .a-num {
  color: var(--color-text);
  font-weight: var(--font-weight-medium);
}

.winner__note--warning {
  padding: var(--space-2-5) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--color-warning-soft);
  color: var(--color-text);
}

.winner__queue {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-2);
}

.winner__note--done {
  color: var(--color-success);
  font-weight: var(--font-weight-medium);
}

@keyframes winner-pop {
  from {
    opacity: 0;
    transform: translateY(14px) scale(0.94);
  }

  to {
    opacity: 1;
    transform: none;
  }
}

@media (prefers-reduced-motion: reduce) {
  .winner {
    animation: none;
  }
}
</style>
