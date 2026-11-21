<script setup lang="ts">
import { computed } from 'vue'
import type { IconName } from '../../icons/icons'
import AIcon from '../AIcon/AIcon.vue'
import type { StatusTone } from '../types'

const props = withDefaults(
  defineProps<{
    tone?: StatusTone
    /** Overrides the default icon for the tone. */
    icon?: IconName
    /** Compact inline banner (inside cards) instead of the full-width board banner. */
    compact?: boolean
  }>(),
  { tone: 'info', icon: undefined },
)

const defaultIcons: Record<StatusTone, IconName> = {
  success: 'check',
  warning: 'refresh',
  danger: 'wifi-off',
  info: 'info',
}
const iconName = computed(() => props.icon ?? defaultIcons[props.tone])
/* Errors interrupt (alert); everything else is announced politely (status). */
const role = computed(() => (props.tone === 'danger' ? 'alert' : 'status'))
</script>

<template>
  <div
    class="a-banner"
    :class="[`a-banner--${tone}`, { 'a-banner--compact': compact }]"
    :role="role"
  >
    <AIcon :name="iconName" :size="compact ? 16 : 18" />
    <div class="a-banner__message"><slot /></div>
    <span v-if="$slots['meta']" class="a-banner__meta a-num"><slot name="meta" /></span>
    <div v-if="$slots['actions']" class="a-banner__actions"><slot name="actions" /></div>
  </div>
</template>

<style scoped>
.a-banner {
  --a-banner-fg: var(--color-info);
  --a-banner-bg: var(--color-info-soft);
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3-5) 18px;
  border-radius: var(--radius-banner);
  background: var(--a-banner-bg);
  color: var(--a-banner-fg);
}

.a-banner--success {
  --a-banner-fg: var(--color-success);
  --a-banner-bg: var(--color-success-soft);
}

.a-banner--warning {
  --a-banner-fg: var(--color-warning);
  --a-banner-bg: var(--color-warning-soft);
}

.a-banner--danger {
  --a-banner-fg: var(--color-danger);
  --a-banner-bg: var(--color-danger-soft);
}

.a-banner--compact {
  gap: var(--space-2-5);
  padding: var(--space-2-5) var(--space-3-5);
  border-radius: var(--radius-md);
  font-size: var(--font-size-md);
}

.a-banner__message {
  flex: 1 1 300px;
  font-weight: var(--font-weight-semibold);
}

.a-banner--compact .a-banner__message {
  flex-basis: 200px;
}

.a-banner__meta {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
}

.a-banner__actions {
  display: flex;
  gap: var(--space-2);
}

.a-banner__actions :deep(a) {
  color: inherit;
  font-weight: var(--font-weight-bold);
}
</style>
