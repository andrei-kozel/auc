<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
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
const router = useRouter()
const tabOf = (query: unknown): RedemptionView => (query === 'recent' ? 'recent' : 'unsettled')
/**
 * `?tab=recent` (the refund toast's "See result") opens the Recent list, also when this page is
 * already open or the browser goes back/forward (review L26). The address follows the tab, so
 * the toast's link always navigates.
 */
const tab = ref<RedemptionView>(tabOf(route.query.tab))
watch(
  () => route.query.tab,
  (query) => {
    tab.value = tabOf(query)
  },
)
watch(tab, (value) => {
  if (tabOf(route.query.tab) === value) return
  const query = { ...route.query }
  if (value === 'recent') query.tab = 'recent'
  else delete query.tab
  void router.replace({ query })
})
/** A list is mounted the first time its tab is shown, and kept (review L34). */
const shown = ref<ReadonlySet<RedemptionView>>(new Set([tab.value]))
watch(tab, (value) => {
  if (!shown.value.has(value)) shown.value = new Set([...shown.value, value])
})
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
          <!-- Both lists carry the unsettled count (the first tab's badge). -->
          <template #unsettled>
            <RedemptionsTable
              v-if="shown.has('unsettled')"
              view="unsettled"
              :active="tab === 'unsettled'"
              @unsettled="(n) => (unsettled = n)"
            />
          </template>
          <template #recent>
            <RedemptionsTable
              v-if="shown.has('recent')"
              view="recent"
              :active="tab === 'recent'"
              @unsettled="(n) => (unsettled = n)"
            />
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
    padding: var(--space-3) var(--space-4) var(--space-2);
  }
}

/* The cards have their own room above the first line. */
@media (max-width: 899px) {
  .redemptions__card :deep(.a-tabs__panel) {
    padding-top: var(--space-1);
  }
}
</style>
