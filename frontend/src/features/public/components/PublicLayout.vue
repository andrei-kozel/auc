<script setup lang="ts">
import { defineAsyncComponent, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { ALogo } from '@/shared/ui'
import LocaleSwitch from '@/shared/i18n/LocaleSwitch.vue'
import { closeReport, openReport, reportState, type ReportTarget } from '../report'

// Loaded on first use: the report form and Turnstile stay out of the page's first load.
const ReportDialog = defineAsyncComponent(() => import('@/features/report/ReportDialog.vue'))

/**
 * Frame of the public pages (design "carlic_live — auction history"): the auc mark, the
 * streamer's handle, the language switch, and a footer with the page's links.
 */
const props = defineProps<{
  handle?: string
  /** What the footer's "Report" link reports (none: no link). */
  reportTarget?: ReportTarget
}>()

const { t } = useI18n()
const route = useRoute()
const reportUsed = ref(false)
watch(
  () => reportState.open,
  (open) => {
    if (open) reportUsed.value = true
  },
  { immediate: true },
)
watch(
  () => route.fullPath,
  () => closeReport(),
)
onBeforeUnmount(() => closeReport())

function reportPage() {
  if (props.handle && props.reportTarget) openReport(props.handle, props.reportTarget)
}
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
      <LocaleSwitch compact />
    </header>
    <main class="public__main">
      <slot />
    </main>
    <footer class="public__footer">
      <slot name="footer" />
      <nav class="public__links" :aria-label="t('report.footerLabel')">
        <button
          v-if="handle && reportTarget"
          type="button"
          class="public__link"
          data-test="footer-report"
          @click="reportPage"
        >
          {{ t('report.link') }}
        </button>
        <RouterLink
          :to="handle ? { path: '/privacy', query: { handle } } : '/privacy'"
          class="public__link"
          data-test="footer-privacy"
          >{{ t('privacy.link') }}</RouterLink
        >
      </nav>
      <a href="/" class="public__made">{{ t('public.madeWith', { app: t('app.name') }) }}</a>
    </footer>
    <ReportDialog
      v-if="reportUsed && reportState.target"
      v-model:open="reportState.open"
      :handle="reportState.handle"
      :target="reportState.target"
    />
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
  width: 100%;
  max-width: var(--layout-max-width);
  margin: 0 auto;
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
  color: var(--color-text-2);
}

/* A handle that is too long goes on in a second line: it is never cut. */
.public__handle {
  display: flex;
  align-items: center;
  min-width: 0;
  min-height: var(--control-height-md);
  color: var(--color-text);
  font-weight: var(--font-weight-semibold);
  line-height: 1.2;
  text-decoration: none;
  overflow-wrap: anywhere;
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

/* While something loads the page keeps a full screen, so the footer is not drawn first and then
   pushed away. */
.public__main:has([aria-busy='true']) {
  min-height: 100dvh;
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

.public__links {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: var(--space-1) var(--space-4);
}

.public__footer :deep(a:hover),
.public__footer :deep(button:hover) {
  color: var(--color-text);
}

/* Phones: the page's links in one line, who made it under them. */
@media (max-width: 480px) {
  .public__main {
    gap: var(--space-3);
  }

  .public__footer {
    flex-direction: column;
    gap: 0;
  }
}
</style>
