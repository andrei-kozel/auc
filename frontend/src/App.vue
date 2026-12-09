<script setup lang="ts">
import { computed, defineAsyncComponent } from 'vue'
import { RouterView, useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AToastRegion from './shared/ui/components/AToast/AToastRegion.vue'

const { t } = useI18n()
const route = useRoute()

const AppChrome = defineAsyncComponent(() => import('./app/AppChrome.vue'))

/**
 * Public pages (`meta.public`) are anonymous and cookie-free: the signed-in app's app-wide pieces
 * stay unmounted there (m5-design §9.2). Nothing is mounted before the first route resolves, so
 * a public page never starts them even for a moment.
 */
const signedInApp = computed(() => route.matched.length > 0 && route.meta.public !== true)
</script>

<template>
  <RouterView />
  <AppChrome v-if="signedInApp" />
  <AToastRegion :dismiss-label="t('toast.dismiss')" :label="t('toast.region')" />
</template>
