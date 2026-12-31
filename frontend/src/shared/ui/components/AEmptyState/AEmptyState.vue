<script setup lang="ts">
import type { IconName } from '../../icons/icons'
import AIcon from '../AIcon/AIcon.vue'

withDefaults(
  defineProps<{
    title: string
    description?: string
    icon?: IconName
    /** accent: an action is expected (no lots yet) · neutral: nothing to do (queue clear) */
    tone?: 'accent' | 'neutral'
    headingLevel?: 1 | 2 | 3 | 4
    /** Less padding, for small panels (e.g. an empty bid queue). */
    compact?: boolean
  }>(),
  { description: undefined, icon: undefined, tone: 'neutral', headingLevel: 2 },
)
</script>

<template>
  <div class="a-empty" :class="[`a-empty--${tone}`, { 'a-empty--compact': compact }]">
    <span v-if="icon || $slots['icon']" class="a-empty__icon">
      <slot name="icon"><AIcon v-if="icon" :name="icon" :size="28" /></slot>
    </span>
    <component :is="`h${headingLevel}`" class="a-empty__title">{{ title }}</component>
    <p v-if="description" class="a-empty__description">{{ description }}</p>
    <div v-if="$slots['default']" class="a-empty__actions"><slot /></div>
  </div>
</template>

<style scoped>
.a-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-8) var(--space-6);
  text-align: center;
}

.a-empty--compact {
  gap: var(--space-2);
  padding: var(--space-4) var(--space-3);
}

.a-empty__icon {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 72px;
  height: 72px;
  border-radius: var(--radius-pill);
  background: var(--color-surface-2);
  color: var(--color-text-2);
}

.a-empty--accent .a-empty__icon {
  background: var(--color-accent-soft);
  color: var(--color-accent-fg);
}

.a-empty__title {
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

.a-empty__description {
  max-width: 40ch;
  font-size: var(--font-size-base);
  color: var(--color-text-2);
}

.a-empty__actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: var(--space-2);
  max-width: 100%;
  margin-top: var(--space-1);
}
</style>
