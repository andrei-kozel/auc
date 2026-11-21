<script setup lang="ts">
withDefaults(
  defineProps<{
    /** Element to render, e.g. "section" or "article". */
    as?: string
    /** raised: surface + shadow-1 (cards) · flat: surface-2 (nested tiles) · outlined: surface + border */
    variant?: 'raised' | 'flat' | 'outlined'
    padding?: 'none' | 'sm' | 'md' | 'lg'
    /** inner 16 · lg 22 (cards) · xl 28 (panels) */
    radius?: 'inner' | 'lg' | 'xl'
  }>(),
  { as: 'div', variant: 'raised', padding: 'md', radius: 'lg' },
)
</script>

<template>
  <component
    :is="as"
    class="a-card"
    :class="[`a-card--${variant}`, `a-card--pad-${padding}`, `a-card--radius-${radius}`]"
  >
    <header v-if="$slots['header']" class="a-card__header"><slot name="header" /></header>
    <slot />
    <footer v-if="$slots['footer']" class="a-card__footer"><slot name="footer" /></footer>
  </component>
</template>

<style scoped>
.a-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
  color: var(--color-text);
}

.a-card--raised {
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.a-card--flat {
  background: var(--color-surface-2);
}

.a-card--outlined {
  background: var(--color-surface);
  border: var(--border-width) solid var(--color-border);
}

.a-card--pad-none {
  padding: 0;
}

.a-card--pad-sm {
  padding: var(--space-3-5);
}

.a-card--pad-md {
  padding: var(--space-5);
}

.a-card--pad-lg {
  padding: calc(var(--space-6) + var(--space-1));
}

.a-card--radius-inner {
  border-radius: var(--radius-inner);
}

.a-card--radius-lg {
  border-radius: var(--radius-lg);
}

.a-card--radius-xl {
  border-radius: var(--radius-xl);
}

.a-card__header {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.a-card__footer {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
}
</style>
