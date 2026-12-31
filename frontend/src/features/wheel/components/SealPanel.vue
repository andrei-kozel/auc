<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { AIcon, AIconButton } from '@/shared/ui'
import type { Seal } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'

/**
 * Verifiable random (M7-03, m7-wheels-design §4) in one line (WH-11): that the spin is fair, its
 * ticket, and after the result the page where anyone can check it. The fingerprint stands on the
 * ticket's page; it can be copied here before the spin.
 */
defineProps<{
  /** The seal of the spin or game that is on, else of the next one: null while it is made. */
  seal?: Seal | null
  /** The seal of the result on show. */
  checked?: Seal
}>()
const emit = defineEmits<{ copy: [] }>()

const { t } = useI18n()
const fmt = useFormat()
</script>

<template>
  <section class="seal" :aria-label="t('wheelGame.seal.title')" data-test="wheel-seal">
    <AIcon name="shield" :size="16" />
    <template v-if="seal">
      <span :title="seal.hash">{{ t('wheelGame.seal.fair') }}</span>
      <span aria-hidden="true">·</span>
      <a
        :href="`/tickets/${seal.id}`"
        target="_blank"
        rel="noopener"
        class="seal__link a-num"
        :aria-label="t('wheelGame.seal.openTicket', { n: fmt.num(seal.n) })"
        data-test="seal-ticket"
      >
        {{ t('wheelGame.seal.ticket', { n: fmt.num(seal.n) }) }}
      </a>
      <AIconButton
        icon="link"
        size="sm"
        variant="ghost"
        :label="t('wheelGame.seal.copy')"
        :title="t('wheelGame.seal.copy')"
        data-test="seal-copy"
        @click="emit('copy')"
      />
    </template>
    <span v-else-if="seal === null">{{ t('wheelGame.seal.preparing') }}</span>
    <a
      v-if="checked"
      :href="`/tickets/${checked.id}`"
      target="_blank"
      rel="noopener"
      class="seal__link"
      :aria-label="t('wheelGame.seal.checkLabel')"
      data-test="seal-check"
    >
      {{ t('wheelGame.seal.check') }}
    </a>
  </section>
</template>

<style scoped>
.seal {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-1-5);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
  white-space: nowrap;
}

.seal__link {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-md);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}
</style>
