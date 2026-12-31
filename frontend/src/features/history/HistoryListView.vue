<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { ABanner, AButton, AEmptyState, ASkeleton, APageTitle, useToast } from '@/shared/ui'
import { api } from '@/shared/api/http'
import type { AuctionList, AuctionSummary } from '@/shared/api/contract'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import AppShell from '@/features/shell/AppShell.vue'
import { useSettingsStore } from '@/features/settings/store'
import SettingsFailedNotice from '@/features/settings/components/SettingsFailedNotice.vue'
import { useAuthStore } from '@/features/auth/store'
import { publicPageApi } from '@/features/settings/publicPageApi'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'
import HistoryRow from './HistoryRow.vue'

/** /history: the streamer's ended auctions, newest first (M1-08; private in M1). */
const { t } = useI18n()
const router = useRouter()
const settingsStore = useSettingsStore()
/**
 * Hide amounts covers history too (product owner): amounts and chances are masked while the
 * setting is on, and until the settings are known, so a blind auction never flashes its numbers.
 */
const hideAmounts = computed(() => settingsStore.effectiveHideAmounts)

/** One line per auction with everything on it (DT-05); narrower, name, winner and date (PG-11). */
const wide = useMediaQuery('(min-width: 900px)')

const items = shallowRef<AuctionSummary[]>([])
const cursor = ref<string | undefined>()
const status = ref<'loading' | 'ready' | 'error'>('loading')
const loadingMore = ref(false)
const failure = ref('')
/** Why the last "Load more" failed; the list and the button (to retry) stay. */
const moreFailure = ref('')

async function fetchPage(after?: string): Promise<AuctionList> {
  const query = new URLSearchParams({ status: 'ended', limit: '20' })
  if (after) query.set('cursor', after)
  return api.get<AuctionList>(`/api/v1/auctions?${query.toString()}`)
}

async function load() {
  status.value = 'loading'
  try {
    const page = await fetchPage()
    items.value = page.items ?? []
    cursor.value = page.nextCursor || undefined
    status.value = 'ready'
  } catch (error) {
    failure.value = apiErrorMessage(error, t)
    status.value = 'error'
  }
}

async function loadMore() {
  if (!cursor.value || loadingMore.value) return
  loadingMore.value = true
  moreFailure.value = ''
  try {
    const page = await fetchPage(cursor.value)
    items.value = [...items.value, ...(page.items ?? [])]
    cursor.value = page.nextCursor || undefined
  } catch (error) {
    moreFailure.value = apiErrorMessage(error, t)
  } finally {
    loadingMore.value = false
  }
}

onMounted(() => {
  void settingsStore.ensureLoaded().catch(() => {})
  void load()
})

// ── M5-04: hide an auction from the public page ──
const toast = useToast()
const auth = useAuthStore()
const handle = computed(() => auth.me?.streamer?.handle ?? '')
const visibilityBusy = ref(new Set<string>())

function replaceItem(id: string, change: Partial<AuctionSummary>) {
  items.value = items.value.map((item) => (item.id === id ? { ...item, ...change } : item))
}

async function setHidden(item: AuctionSummary, hidden: boolean) {
  if (visibilityBusy.value.has(item.id)) return
  visibilityBusy.value = new Set([...visibilityBusy.value, item.id])
  const before = Boolean(item.hidden)
  replaceItem(item.id, { hidden })
  try {
    await publicPageApi.setAuctionHidden(item.id, hidden)
    toast.show({
      message: hidden ? t('history.hiddenToast') : t('history.shownToast'),
      tone: 'success',
    })
  } catch (error) {
    replaceItem(item.id, { hidden: before })
    toast.show({
      message: `${t('history.visibilityFailed')} ${apiErrorMessage(error, t)}`,
      tone: 'danger',
    })
  } finally {
    const next = new Set(visibilityBusy.value)
    next.delete(item.id)
    visibilityBusy.value = next
  }
}
</script>

<template>
  <AppShell>
    <div class="history">
      <header>
        <APageTitle>{{ t('history.title') }}</APageTitle>
        <p class="history__lead">{{ t('history.lead') }}</p>
      </header>

      <SettingsFailedNotice />

      <section
        v-if="status === 'loading'"
        class="history__list"
        aria-busy="true"
        :aria-label="t('history.loading')"
      >
        <ASkeleton v-for="n in 4" :key="n" shape="block" :height="wide ? '56px' : '88px'" />
      </section>

      <ABanner v-else-if="status === 'error'" tone="danger">
        {{ t('history.loadFailed') }} {{ failure }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="load">{{ t('common.retry') }}</AButton>
        </template>
      </ABanner>

      <AEmptyState
        v-else-if="items.length === 0"
        :title="t('history.emptyTitle')"
        :description="t('history.emptyDescription')"
        icon="clock"
        :heading-level="2"
        data-test="history-empty"
      >
        <AButton variant="secondary" @click="router.push('/')">{{ t('history.toBoard') }}</AButton>
      </AEmptyState>

      <template v-else>
        <ul
          class="history__rows"
          :class="{ 'history__rows--wide': wide }"
          :aria-label="t('history.listLabel')"
        >
          <HistoryRow
            v-for="item in items"
            :key="item.id"
            :item="item"
            :hide-amounts="hideAmounts"
            :handle="handle"
            :busy="visibilityBusy.has(item.id)"
            :wide="wide"
            @hide="(hidden) => setHidden(item, hidden)"
          />
        </ul>
        <ABanner v-if="moreFailure" tone="danger" compact data-test="history-more-error">
          {{ t('history.loadMoreFailed') }} {{ moreFailure }}
        </ABanner>
        <AButton
          v-if="cursor"
          variant="secondary"
          class="history__more"
          :loading="loadingMore"
          data-test="history-more"
          @click="loadMore"
        >
          {{ t('history.loadMore') }}
        </AButton>
      </template>
    </div>
  </AppShell>
</template>

<style scoped>
.history {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}

.history__lead {
  margin-top: var(--space-1);
  color: var(--color-text-2);
}

.history__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  margin: 0;
  padding: 0;
  list-style: none;
}

.history__rows {
  margin: 0;
  padding: var(--space-1) 0;
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
  list-style: none;
}

/* Name, type, date, winner, counts, "⋯": every row takes its columns from here. */
.history__rows--wide {
  display: grid;
  grid-template-columns:
    minmax(0, 1.3fr) fit-content(120px) max-content minmax(0, 1fr)
    max-content auto;
  overflow: hidden;
}

@media (max-width: 1199px) {
  .history__rows--wide {
    grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr) auto;
  }
}

.history__more {
  align-self: center;
}
</style>
