<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ALogo } from '@/shared/ui'
import LocaleSwitch from '@/shared/i18n/LocaleSwitch.vue'

/**
 * Frame of the public pages (design "carlic_live — auction history"): the auc mark, the
 * streamer's handle, the language switch, and a footer with the page's links.
 */
defineProps<{ handle?: string }>()

const { t } = useI18n()
</script>

<template>
  <div class="public">
    <header class="public__header">
      <RouterLink
        :to="handle ? `/@${handle}` : '/'"
        class="public__brand"
        :aria-label="handle ? t('public.home', { handle }) : t('app.name')"
      >
        <ALogo :label="t('app.name')" />
      </RouterLink>
      <template v-if="handle">
        <span class="public__sep" aria-hidden="true">/</span>
        <RouterLink :to="`/@${handle}`" class="public__handle" data-test="public-handle">{{
          `@${handle}`
        }}</RouterLink>
      </template>
      <span class="public__spacer" />
      <LocaleSwitch />
    </header>
    <main class="public__main">
      <slot />
    </main>
    <footer class="public__footer">
      <slot name="footer" />
      <a href="/" class="public__made">{{ t('public.madeWith', { app: t('app.name') }) }}</a>
    </footer>
  </div>
</template>

<style scoped>
.public {
  display: flex;
  flex-direction: column;
  min-height: 100dvh;
  background: var(--color-bg);
}

.public__header {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) clamp(var(--space-3), 4vw, var(--space-12));
}

.public__brand {
  display: flex;
  min-height: var(--control-height-md);
  align-items: center;
  color: var(--color-text);
  text-decoration: none;
  border-radius: var(--radius-control);
}

.public__sep {
  color: var(--color-text-3);
}

.public__handle {
  display: inline-flex;
  align-items: center;
  min-width: 0;
  min-height: var(--control-height-md);
  overflow: hidden;
  color: var(--color-text);
  font-weight: var(--font-weight-semibold);
  text-decoration: none;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.public__spacer {
  flex: 1 1 auto;
}

.public__main {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: var(--space-5);
  width: 100%;
  max-width: var(--layout-max-width);
  margin: 0 auto;
  padding: 0 clamp(var(--space-3), 4vw, var(--space-12)) var(--space-10);
}

.public__footer {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: var(--space-1) var(--space-4);
  padding: var(--space-4) var(--space-3) var(--space-6);
  border-top: var(--border-width) solid var(--color-border);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.public__footer :deep(a),
.public__footer :deep(button) {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-md);
  padding: 0 var(--space-1);
  border: 0;
  background: none;
  color: var(--color-text-2);
  font: inherit;
  text-decoration: underline;
  text-underline-offset: 3px;
  cursor: pointer;
}

.public__footer :deep(a:hover),
.public__footer :deep(button:hover) {
  color: var(--color-text);
}
</style>
