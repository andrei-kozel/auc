<script setup lang="ts">
import { ASegmented } from '@/shared/ui'
import { useTheme, type ThemePreference } from '@/shared/ui/composables/useTheme'
import type { Palette } from '@/shared/ui/tokens'
import DsShowcase from './DsShowcase.vue'

/*
 * Living style guide (dev builds only). Every token and component is rendered twice, once in
 * a dark scope and once in a light scope, using the same data-theme / data-palette attributes
 * the app sets on <html>. The switch in the header changes the page chrome (and <html>).
 */
const { preference, palette, setPreference, setPalette } = useTheme()

const themeOptions: { value: ThemePreference; label: string }[] = [
  { value: 'dark', label: 'Dark' },
  { value: 'light', label: 'Light' },
  { value: 'system', label: 'System' },
]
const paletteOptions: { value: Palette; label: string }[] = [
  { value: 'sage', label: 'Sage' },
  { value: 'caesar', label: 'Caesar' },
  { value: 'stratos', label: 'Stratos' },
]
</script>

<template>
  <div class="ds">
    <header class="ds__header">
      <div>
        <h1 class="a-text-display">auc design system</h1>
        <p class="ds__lead">
          Tokens and base components from <code>docs/ui/auc — Twitch auction UI.html</code>. Docs:
          <code>docs/design-system.md</code>.
        </p>
      </div>
      <div class="ds__controls">
        <ASegmented
          :model-value="preference"
          :options="themeOptions"
          label="Page theme"
          size="sm"
          @update:model-value="setPreference"
        />
        <ASegmented
          :model-value="palette"
          :options="paletteOptions"
          label="Palette"
          size="sm"
          @update:model-value="setPalette"
        />
      </div>
    </header>

    <div class="ds__columns">
      <div class="ds__scope" data-theme="dark" :data-palette="palette">
        <div id="ds-portal-dark" />
        <DsShowcase theme="dark" :palette="palette" portal="#ds-portal-dark" />
      </div>
      <div class="ds__scope" data-theme="light" :data-palette="palette">
        <div id="ds-portal-light" />
        <DsShowcase theme="light" :palette="palette" portal="#ds-portal-light" />
      </div>
    </div>
  </div>
</template>

<style scoped>
.ds {
  display: flex;
  flex-direction: column;
  gap: var(--space-8);
  padding: var(--space-8) var(--layout-gutter) var(--space-16);
}

.ds__header {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  justify-content: space-between;
  gap: var(--space-6);
}

.ds__lead {
  margin-top: var(--space-2);
  color: var(--color-text-2);
  font-size: var(--font-size-xl);
}

.ds__controls {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
}

.ds__columns {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 620px), 1fr));
  gap: var(--space-6);
  align-items: start;
}

.ds__scope {
  min-width: 0;
  padding: var(--space-6);
  border-radius: var(--radius-xl);
  border: var(--border-width) solid var(--color-border);
}

@media (max-width: 640px) {
  .ds__scope {
    padding: var(--space-3);
  }
}
</style>
