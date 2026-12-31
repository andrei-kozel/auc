<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { AEmptyState, ALogo } from '@/shared/ui'
import { usePageMeta } from '@/features/public/usePageMeta'

/**
 * Any address the app does not know (PG-15). It says so instead of opening the board, and asks
 * nobody to log in to read it.
 */
const { t } = useI18n()
usePageMeta({ title: () => t('notFound.title'), noindex: () => true })
</script>

<template>
  <main class="not-found" data-test="not-found">
    <ALogo :label="t('app.name')" />
    <AEmptyState
      icon="search"
      :title="t('notFound.title')"
      :description="t('notFound.body')"
      :heading-level="1"
      data-testid="truncation-check"
    >
      <RouterLink to="/" class="not-found__start" data-test="not-found-start">{{
        t('notFound.start')
      }}</RouterLink>
    </AEmptyState>
  </main>
</template>

<style scoped>
.not-found {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-4);
  min-height: 100dvh;
  padding: var(--space-5);
  background: var(--color-bg);
}

.not-found__start {
  display: inline-flex;
  align-items: center;
  min-height: var(--touch-target-min);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-semibold);
}
</style>
