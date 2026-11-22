<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { ATabs } from '@/shared/ui'
import type { RedemptionView } from '@/shared/api/contract'
import { getRealtimeClient } from '@/shared/api/ws'
import AppShell from '@/features/shell/AppShell.vue'
import SettingsFailedNotice from '@/features/settings/components/SettingsFailedNotice.vue'
import { useSettingsStore } from '@/features/settings/store'
import RedemptionsTable from './components/RedemptionsTable.vue'

/**
 * /redemptions (M3-05, M3-06): every channel-point redemption — Unsettled (open ones of ended
 * auctions) and Recent (all, incl. the ones refunded at once) — with Accept / Refund.
 */
const { t } = useI18n()
const settings = useSettingsStore()
const route = useRoute()
/** `?tab=recent` (the refund toast's "See result") opens the Recent list. */
const tab = ref<RedemptionView>(route.query.tab === 'recent' ? 'recent' : 'unsettled')
const unsettled = ref<number | undefined>()

const tabs = computed(() => [
  {
    id: 'unsettled' as const,
    label: t('redemptions.tabUnsettled'),
    ...(unsettled.value !== undefined ? { count: unsettled.value } : {}),
  },
  { id: 'recent' as const, label: t('redemptions.tabRecent') },
])

// Hide amounts covers this page too: the settings decide (masked until they are known).
void settings.ensureLoaded().catch(() => {})

/** `redemptions` messages arrive over the socket: hold it while this page is open. */
let releaseSocket: (() => void) | undefined
onMounted(() => {
  releaseSocket = getRealtimeClient().hold()
})
onBeforeUnmount(() => releaseSocket?.())
</script>

<template>
  <AppShell>
    <div class="redemptions">
      <header>
        <h1 class="a-text-h1">{{ t('redemptions.title') }}</h1>
        <p class="redemptions__lead">{{ t('redemptions.lead') }}</p>
      </header>
      <SettingsFailedNotice />
      <section class="redemptions__card">
        <ATabs v-model="tab" :tabs="tabs" :label="t('redemptions.tabsLabel')">
          <template #unsettled>
            <RedemptionsTable view="unsettled" @unsettled="(n) => (unsettled = n)" />
          </template>
          <template #recent>
            <RedemptionsTable view="recent" />
          </template>
        </ATabs>
      </section>
    </div>
  </AppShell>
</template>

<style scoped>
.redemptions {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}

.redemptions__lead {
  margin-top: var(--space-1);
  color: var(--color-text-2);
}

.redemptions__card {
  padding: var(--space-5) var(--space-6);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

@media (max-width: 640px) {
  .redemptions__card {
    padding: var(--space-4);
  }
}
</style>
