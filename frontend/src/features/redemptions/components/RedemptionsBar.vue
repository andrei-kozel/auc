<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, ACheckbox, AIconButton } from '@/shared/ui'
import type { Redemption, RedemptionActionKind } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { isOpen, totalOf } from '../selection'

/**
 * What to do with the ticked redemptions, where the list is cards (PG-03): a bar above the phone's
 * menu, there only while something is ticked or a result is to be read (`result` slot).
 */
const props = defineProps<{ rows: readonly Redemption[]; all: boolean; hideAmounts: boolean }>()
const emit = defineEmits<{
  ask: [action: RedemptionActionKind]
  all: [on: boolean]
  /** The room the bar covers, for the end of the list. */
  height: [px: number]
}>()

const { t } = useI18n()
const fmt = useFormat()

const open = computed(() => props.rows.filter(isOpen))
const text = computed(() => {
  const n = props.rows.length
  const parts = [t('redemptions.selected', { n: fmt.num(n) }, n)]
  if (open.value.length === 0) parts.push(t('redemptions.noneOpen'))
  else {
    if (open.value.length < n)
      parts.push(t('redemptions.someOpen', { n: fmt.num(open.value.length) }))
    if (!props.hideAmounts) parts.push(t('redemptions.points', { n: fmt.num(totalOf(open.value)) }))
  }
  return parts.join(' · ')
})

const root = ref<HTMLElement>()
let sizes: ResizeObserver | undefined
onMounted(() => {
  if (!root.value || typeof ResizeObserver === 'undefined') return
  sizes = new ResizeObserver(() => emit('height', root.value?.offsetHeight ?? 0))
  sizes.observe(root.value)
})
onBeforeUnmount(() => sizes?.disconnect())
</script>

<template>
  <section
    ref="root"
    class="bar"
    :aria-label="t('redemptions.barLabel')"
    data-test="redemptions-bar"
  >
    <slot name="result" />
    <template v-if="rows.length">
      <div class="bar__line">
        <ACheckbox
          :model-value="all"
          :indeterminate="!all"
          class="bar__all"
          data-test="redemptions-select-all"
          @update:model-value="(on: boolean) => emit('all', on)"
        >
          <span aria-hidden="true">{{ t('redemptions.all') }}</span>
          <span class="a-visually-hidden">{{ t('redemptions.selectAll') }}</span>
        </ACheckbox>
        <p class="bar__text a-num" aria-live="polite" data-test="redemptions-selected">
          {{ text }}
        </p>
        <AIconButton
          icon="x"
          variant="ghost"
          size="lg"
          :label="t('redemptions.clear')"
          data-test="redemptions-clear"
          @click="emit('all', false)"
        />
      </div>
      <AButtonRow fill>
        <AButton
          variant="secondary"
          icon-start="undo"
          class="bar__do"
          :soft-disabled="open.length === 0"
          data-test="redemptions-refund"
          @click="emit('ask', 'refund')"
          >{{ t('redemptions.refund') }}</AButton
        >
        <AButton
          variant="secondary"
          icon-start="check"
          class="bar__do"
          :soft-disabled="open.length === 0"
          data-test="redemptions-accept"
          @click="emit('ask', 'accept')"
          >{{ t('redemptions.accept') }}</AButton
        >
      </AButtonRow>
    </template>
  </section>
</template>

<style scoped>
.bar {
  position: sticky;
  bottom: var(--space-3);
  z-index: var(--z-sticky);
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-1) var(--space-3) var(--space-3);
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-2);
}

/* On a phone it stands on the menu, over the whole width, wherever the list ends. */
@media (max-width: 640px) {
  .bar {
    position: fixed;
    inset: auto 0 var(--shell-bar-height);
    max-height: calc(100dvh - var(--shell-bar-height));
    overflow-y: auto;
    border-width: var(--border-width) 0 0;
    border-radius: var(--radius-xl) var(--radius-xl) 0 0;
  }
}

.bar__line {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.bar__all {
  flex: none;
}

.bar__text {
  flex: 1 1 auto;
  min-width: 0;
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.bar__do {
  flex-basis: 0;
}
</style>
