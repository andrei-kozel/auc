<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AIcon } from '@/shared/ui'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { percentOf } from '../model'

/**
 * The result of a spin (design "3b · Winner reveal"): the winner, its chance and the chance of
 * any lot at or below it (SPEC "interesting facts"), then Confirm (auction wheel) or Spin again.
 */
const props = defineProps<{
  source: 'auction' | 'own'
  name: string
  weight: number
  total: number
  atOrBelow: number
  /** Hide amounts: chances reveal the standings, so they are masked. */
  hidden?: boolean
  /** Auction: the spin can be confirmed (lots unchanged, auction live). */
  canConfirm?: boolean
  /** Auction: lots changed since the spin. */
  stale?: boolean
  /** Auction: ended with this winner. */
  ended?: boolean
  /** Why spinning again is not possible now (shown on the Spin button instead). */
  respinBlocked?: boolean
  respinBusy?: boolean
}>()
const emit = defineEmits<{ respin: []; confirm: [] }>()

const { t } = useI18n()
const fmt = useFormat()

const chance = computed(() =>
  props.hidden ? maskedAmount : `${fmt.pct(percentOf(props.weight, props.total))}%`,
)
const atOrBelowChance = computed(() =>
  props.hidden ? maskedAmount : `${fmt.pct(percentOf(props.atOrBelow, props.total))}%`,
)
</script>

<template>
  <section class="reveal" aria-labelledby="wheel-winner-name" data-test="wheel-winner">
    <p class="reveal__eyebrow">
      <AIcon name="trophy" :size="16" />
      {{ source === 'auction' ? t('winner.eyebrowAuction') : t('winner.eyebrowOwn') }}
    </p>
    <h2 id="wheel-winner-name" class="reveal__name" tabindex="-1" data-test="wheel-winner-name">
      {{ name || '—' }}
    </h2>
    <dl class="reveal__facts">
      <div class="reveal__fact">
        <dt>{{ t('winner.chance') }}</dt>
        <dd class="reveal__value a-num" data-test="wheel-winner-chance">{{ chance }}</dd>
        <dd class="reveal__hint">
          {{
            hidden
              ? t('winner.chanceHintHidden')
              : t('winner.chanceHint', { total: fmt.num(total) })
          }}
        </dd>
      </div>
      <div class="reveal__fact">
        <dt>{{ t('winner.atOrBelow') }}</dt>
        <dd class="reveal__value a-num" data-test="wheel-winner-at-or-below">
          {{ atOrBelowChance }}
        </dd>
        <dd class="reveal__hint">{{ t('winner.atOrBelowHint') }}</dd>
      </div>
    </dl>
    <p v-if="ended" class="reveal__note reveal__note--done" role="status">
      {{ t('winner.ended') }}
    </p>
    <p v-else-if="stale" class="reveal__note reveal__note--warning" data-test="wheel-winner-stale">
      {{ t('winner.stale') }}
    </p>
    <p v-else-if="source === 'own'" class="reveal__note">{{ t('winner.ownNote') }}</p>
    <div v-if="!ended" class="reveal__actions">
      <AButton
        v-if="source === 'auction' && !stale"
        icon-start="check"
        :soft-disabled="!canConfirm"
        data-test="wheel-confirm"
        @click="canConfirm && emit('confirm')"
      >
        {{ t('winner.confirm') }}
      </AButton>
      <AButton
        variant="secondary"
        icon-start="refresh"
        :soft-disabled="respinBlocked"
        :loading="respinBusy"
        data-test="wheel-respin"
        @click="!respinBlocked && emit('respin')"
      >
        {{ t('winner.respin') }}
      </AButton>
    </div>
  </section>
</template>

<style scoped>
.reveal {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  width: 100%;
  max-width: 560px;
  padding: var(--space-5);
  border: 2px solid var(--color-accent);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
}

.reveal__eyebrow {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--color-accent-fg);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-extrabold);
  letter-spacing: 0.14em;
  text-transform: uppercase;
}

.reveal__name {
  font-family: var(--font-display);
  font-size: var(--font-size-9xl);
  font-weight: var(--font-weight-extrabold);
  line-height: var(--line-height-heading);
  overflow-wrap: anywhere;
}

.reveal__facts {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: var(--space-2-5);
  margin: 0;
}

.reveal__fact {
  display: flex;
  flex-direction: column;
  gap: var(--space-0-5);
  padding: var(--space-3-5);
  border-radius: var(--radius-banner);
  background: var(--color-surface-2);
}

.reveal__fact dt,
.reveal__hint {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.reveal__fact dd {
  margin: 0;
}

.reveal__value {
  font-family: var(--font-display);
  font-size: var(--font-size-7xl);
  font-weight: var(--font-weight-bold);
}

.reveal__note {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.reveal__note--warning {
  padding: var(--space-2-5) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--color-warning-soft);
  color: var(--color-text);
}

.reveal__note--done {
  color: var(--color-success);
  font-weight: var(--font-weight-semibold);
}

.reveal__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.reveal__actions > :first-child {
  flex: 1 1 auto;
}
</style>
