<script setup lang="ts">
withDefaults(
  defineProps<{
    /** Wordmark text (the product name, from i18n). */
    label: string
    /** md: 30 px mark (headers) · lg: 36 px mark (login hero) */
    size?: 'md' | 'lg'
    /** accent: accent-coloured mark · inherit: mark in the current text colour */
    tone?: 'accent' | 'inherit'
    /** Show only the mark (navigation rail); the wordmark stays for screen readers. */
    markOnly?: boolean
  }>(),
  { size: 'md', tone: 'accent' },
)
</script>

<template>
  <span class="a-logo" :class="[`a-logo--${size}`, `a-logo--${tone}`]">
    <!-- Mark from the "10 Login" / "10b Onboarding" boards. -->
    <svg
      class="a-logo__mark"
      viewBox="0 0 32 32"
      fill="none"
      stroke="currentColor"
      stroke-width="3.2"
      stroke-linecap="round"
      aria-hidden="true"
    >
      <path
        d="M16 3v6M16 23v6M3 16h6M23 16h6M6.8 6.8l4.2 4.2M21 21l4.2 4.2M6.8 25.2l4.2-4.2M21 11l4.2-4.2"
      />
    </svg>
    <span class="a-logo__label" :class="{ 'a-visually-hidden': markOnly }">{{ label }}</span>
  </span>
</template>

<style scoped>
.a-logo {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2-5);
  color: inherit;
}

.a-logo__mark {
  flex: none;
  width: var(--logo-mark-md);
  height: var(--logo-mark-md);
}

.a-logo--accent .a-logo__mark {
  color: var(--color-accent-fg);
}

.a-logo__label {
  font-family: var(--font-display);
  font-size: var(--font-size-4xl);
  font-weight: var(--font-weight-extrabold);
  line-height: var(--line-height-none);
  letter-spacing: var(--letter-spacing-display);
}

.a-logo--lg .a-logo__mark {
  width: var(--logo-mark-lg);
  height: var(--logo-mark-lg);
}

.a-logo--lg .a-logo__label {
  font-size: var(--font-size-5xl);
}
</style>
