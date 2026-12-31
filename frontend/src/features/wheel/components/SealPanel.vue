<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AIcon, AIconButton, useToast } from '@/shared/ui'
import type { Seal } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'

/**
 * Verifiable random under the auction wheel (M7-03, m7-wheels-design §4): the fingerprint shown
 * before the spin, its ticket, and after the result the page where anyone can check it.
 */
const props = defineProps<{
  /** The seal of the spin or game that is on, else of the next one: null while it is made. */
  seal?: Seal | null
  /** `seal` belongs to a spin or game that is on. */
  inUse: boolean
  /** The seal of the result on show. */
  checked?: Seal
}>()

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()

const ShortHash = 12
const short = computed(() => props.seal?.hash.slice(0, ShortHash) ?? '')

async function copy() {
  if (!props.seal) return
  try {
    await navigator.clipboard.writeText(props.seal.hash)
    toast.show({ message: t('wheelGame.seal.copied'), tone: 'success' })
  } catch {
    toast.show({ message: t('wheelGame.seal.copyFailed'), tone: 'danger' })
  }
}
</script>

<template>
  <section class="seal" :aria-label="t('wheelGame.seal.title')" data-test="wheel-seal">
    <AIcon name="shield" :size="16" />
    <template v-if="seal">
      <span class="seal__label">{{
        inUse ? t('wheelGame.seal.now') : t('wheelGame.seal.next')
      }}</span>
      <span class="seal__value">
        <code class="seal__hash" :title="seal.hash" data-test="seal-hash">{{ short }}…</code>
        <AIconButton
          icon="link"
          size="sm"
          variant="ghost"
          :label="t('wheelGame.seal.copy')"
          data-test="seal-copy"
          @click="copy"
        />
      </span>
      <a
        :href="`/tickets/${seal.id}`"
        target="_blank"
        rel="noopener"
        class="seal__link a-num"
        :aria-label="t('wheelGame.seal.openTicket', { n: fmt.num(seal.n) })"
        data-test="seal-ticket"
      >
        {{ t('wheelGame.seal.ticket', { n: fmt.num(seal.n) }) }}
        <AIcon name="external-link" :size="14" />
      </a>
    </template>
    <span v-else-if="seal === null" class="seal__label">{{ t('wheelGame.seal.preparing') }}</span>
    <a
      v-if="checked"
      :href="`/tickets/${checked.id}`"
      target="_blank"
      rel="noopener"
      class="seal__link seal__link--check"
      :aria-label="t('wheelGame.seal.checkLabel')"
      data-test="seal-check"
    >
      {{ t('wheelGame.seal.check') }}
      <AIcon name="external-link" :size="14" />
    </a>
  </section>
</template>

<style scoped>
.seal {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: var(--space-1) var(--space-3);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.seal__value {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
}

.seal__hash {
  color: var(--color-text);
  font-family: var(--font-mono);
}

.seal__link {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  min-height: var(--control-height-md);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

.seal__link--check {
  font-weight: var(--font-weight-semibold);
}
</style>
