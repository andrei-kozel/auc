<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ABadge, AIcon } from '@/shared/ui'

/** The settings on a phone: every section is a link; one with unsaved changes says so. */
defineProps<{ items: { id: string; label: string }[]; unsaved: ReadonlySet<string> }>()

const { t } = useI18n()
</script>

<template>
  <nav class="list" :aria-label="t('settings.sections')" data-test="settings-list">
    <RouterLink
      v-for="item in items"
      :key="item.id"
      :to="{ hash: `#${item.id}` }"
      class="list__link"
      :data-section="item.id"
    >
      <span class="list__label" data-testid="truncation-check">{{ item.label }}</span>
      <ABadge v-if="unsaved.has(item.id)" tone="warning" size="sm">{{
        t('settings.unsavedShort')
      }}</ABadge>
      <AIcon name="chevron-right" :size="16" class="list__icon" />
    </RouterLink>
  </nav>
</template>

<style scoped>
.list {
  display: flex;
  flex-direction: column;
  padding: var(--space-1) var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.list__link {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-height: var(--control-height-lg);
  color: var(--color-text);
  font-weight: var(--font-weight-medium);
  text-decoration: none;
}

.list__link + .list__link {
  border-top: var(--border-width) solid var(--color-border);
}

.list__label {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
}

.list__icon {
  flex: none;
  color: var(--color-text-2);
}
</style>
