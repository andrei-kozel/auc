<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { AModal } from '@/shared/ui'

/** A person's score for a checked bid (M6-07): ten buttons, one tap. */
defineProps<{ score?: number }>()
const emit = defineEmits<{ score: [value: number] }>()
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()

function pick(value: number) {
  open.value = false
  emit('score', value)
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('aiCheck.setScoreTitle')"
    :close-label="t('tableTools.close')"
    size="sm"
  >
    <div class="scores">
      <button
        v-for="n in 10"
        :key="n"
        type="button"
        class="scores__item a-num"
        :aria-label="t('aiCheck.scoreLabel', { score: n })"
        :aria-pressed="n === score"
        :data-test="`check-score-${n}`"
        @click="pick(n)"
      >
        {{ n }}
      </button>
    </div>
  </AModal>
</template>

<style scoped>
.scores {
  display: grid;
  grid-template-columns: repeat(5, 1fr);
  gap: var(--space-2);
}

.scores__item {
  height: var(--control-height-md);
  padding: 0;
  border: var(--border-width) solid var(--color-border-strong);
  border-radius: var(--radius-sm);
  background: transparent;
  font-weight: var(--font-weight-medium);
}

.scores__item:hover {
  background: var(--color-surface-2);
}

.scores__item[aria-pressed='true'] {
  border-color: var(--color-accent);
  background: var(--color-accent);
  color: var(--color-on-accent);
}
</style>
