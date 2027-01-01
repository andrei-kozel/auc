<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { AIcon } from '@/shared/ui'

/**
 * Board · Dashboard links of a moderator's pages for one streamer (M5-05). Shown only to a
 * moderator with View amounts: the dashboard is all amounts. `slim` is for the board's header, which
 * is one line high. On a desktop both are as wide as their words, and the current one is quiet:
 * where you are is no action (DT-03, DT-22).
 */
const props = defineProps<{ handle: string; current: 'board' | 'dashboard'; slim?: boolean }>()
const { t } = useI18n()

const tabs = [
  { id: 'board', icon: 'gavel', to: () => `/mod/${props.handle}` },
  { id: 'dashboard', icon: 'chart', to: () => `/mod/${props.handle}/dashboard` },
] as const
</script>

<template>
  <nav
    class="mod-tabs"
    :class="{ 'mod-tabs--slim': slim }"
    :aria-label="t('dashboard.tabs.label')"
    data-test="mod-tabs"
  >
    <RouterLink
      v-for="tab in tabs"
      :key="tab.id"
      :to="tab.to()"
      class="mod-tabs__link"
      :class="{ 'mod-tabs__link--active': current === tab.id }"
      :aria-current="current === tab.id ? 'page' : undefined"
      :data-test="`mod-tab-${tab.id}`"
    >
      <AIcon :name="tab.icon" :size="18" />
      {{ t(`dashboard.tabs.${tab.id}`) }}
    </RouterLink>
  </nav>
</template>

<style scoped>
.mod-tabs {
  display: flex;
  gap: var(--space-1);
  padding: var(--space-1);
  border-radius: var(--radius-pill);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.mod-tabs__link {
  display: inline-flex;
  flex: 1 1 auto;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  min-height: 44px;
  padding: 0 var(--space-4);
  border-radius: var(--radius-pill);
  color: var(--color-text-2);
  font-weight: var(--font-weight-semibold);
  text-decoration: none;
  transition:
    background-color var(--duration-fast) var(--ease-standard),
    color var(--duration-fast) var(--ease-standard);
}

.mod-tabs__link:hover {
  color: var(--color-text);
}

.mod-tabs__link--active,
.mod-tabs__link--active:hover {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

@media (min-width: 900px) {
  .mod-tabs {
    align-self: flex-start;
  }

  .mod-tabs__link {
    min-height: 36px;
  }

  .mod-tabs__link--active,
  .mod-tabs__link--active:hover {
    background: var(--color-surface-3);
    color: var(--color-text);
  }

  .mod-tabs--slim .mod-tabs__link {
    padding: 0 var(--space-3);
  }
}

@media (prefers-reduced-motion: reduce) {
  .mod-tabs__link {
    transition: none;
  }
}
</style>
