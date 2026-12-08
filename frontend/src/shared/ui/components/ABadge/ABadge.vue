<script setup lang="ts">
import type { IconName } from '../../icons/icons'
import AIcon from '../AIcon/AIcon.vue'
import type { Tone } from '../types'

withDefaults(
  defineProps<{
    tone?: Tone
    /**
     * soft: tinted fill (status, score) · solid: filled with the tone (counts) ·
     * surface: neutral fill with muted text (source badges, chips on cards)
     */
    variant?: 'soft' | 'solid' | 'surface'
    /** sm 22 px (in cards) · md 24 px (default) · lg 32 px (status pills) */
    size?: 'sm' | 'md' | 'lg'
    icon?: IconName
    /** Leading dot. "hollow" marks a not-connected state. */
    dot?: 'solid' | 'hollow'
    /** Dot colour (any CSS colour or var()); defaults to the tone colour. */
    dotColor?: string
    /** Pulsing ring for live edits ("edited by mod_anna"). */
    pulse?: boolean
    numeric?: boolean
  }>(),
  {
    tone: 'neutral',
    variant: 'soft',
    size: 'md',
    icon: undefined,
    dot: undefined,
    dotColor: undefined,
  },
)
</script>

<template>
  <span
    class="a-badge"
    :class="[
      `a-badge--${tone}`,
      `a-badge--${variant}`,
      `a-badge--${size}`,
      { 'a-badge--pulse': pulse, 'a-num': numeric },
    ]"
  >
    <span
      v-if="dot"
      class="a-badge__dot"
      :class="`a-badge__dot--${dot}`"
      :style="dotColor ? { '--a-badge-dot': dotColor } : undefined"
      aria-hidden="true"
    />
    <AIcon v-if="icon" :name="icon" :size="size === 'lg' ? 14 : 12" />
    <slot />
  </span>
</template>

<style scoped>
.a-badge {
  --a-badge-fg: var(--color-text-2);
  --a-badge-bg: var(--color-surface-2);
  --a-badge-dot: var(--a-badge-fg);
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  flex: none;
  height: var(--control-height-xs);
  padding: 0 9px;
  border-radius: var(--radius-pill);
  background: var(--a-badge-bg);
  color: var(--a-badge-fg);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  line-height: 1;
  white-space: nowrap;
}

.a-badge--sm {
  height: 22px;
  padding: 0 var(--space-2);
  font-size: var(--font-size-xs);
}

.a-badge--lg {
  height: var(--control-height-sm);
  padding: 0 var(--space-3);
  gap: var(--space-1-5);
}

.a-badge--accent {
  --a-badge-fg: var(--color-accent-fg);
  --a-badge-bg: var(--color-accent-soft);
}

.a-badge--success {
  --a-badge-fg: var(--color-success);
  --a-badge-bg: var(--color-success-soft);
}

.a-badge--warning {
  --a-badge-fg: var(--color-warning);
  --a-badge-bg: var(--color-warning-soft);
}

.a-badge--danger {
  --a-badge-fg: var(--color-danger);
  --a-badge-bg: var(--color-danger-soft);
}

.a-badge--info {
  --a-badge-fg: var(--color-info);
  --a-badge-bg: var(--color-info-soft);
}

.a-badge--surface {
  --a-badge-bg: var(--color-surface-2);
  color: var(--color-text-2);
}

.a-badge--solid {
  background: var(--a-badge-fg);
  color: var(--color-surface);
}

.a-badge--solid.a-badge--accent {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.a-badge--solid.a-badge--neutral {
  background: var(--color-inverse-bg);
  color: var(--color-inverse-fg);
}

.a-badge__dot {
  flex: none;
  width: 7px;
  height: 7px;
  border-radius: var(--radius-pill);
  background: var(--a-badge-dot);
}

.a-badge--lg .a-badge__dot {
  width: 8px;
  height: 8px;
}

.a-badge__dot--hollow {
  background: transparent;
  border: var(--border-width-strong) solid var(--color-text-3);
}

.a-badge--pulse {
  animation: a-flash var(--duration-flash) var(--ease-in-out) infinite;
}
</style>
