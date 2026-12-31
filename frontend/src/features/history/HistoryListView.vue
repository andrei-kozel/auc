<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'
import { winnerChances } from './winnerFacts'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'
import {
  ABanner,
  AButton,
  AChip,
  AEmptyState,
  ASkeleton,
  APageTitle,
  ASwitch,
  useToast,
} from '@/shared/ui'
import { api } from '@/shared/api/http'
import type { AuctionList, AuctionSummary } from '@/shared/api/contract'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useFormat } from '@/shared/i18n/format'
import { methodText } from '@/shared/lib/winnerMethod'
import AppShell from '@/features/shell/AppShell.vue'
import { useSettingsStore } from '@/features/settings/store'
import SettingsFailedNotice from '@/features/settings/components/SettingsFailedNotice.vue'
import { auctionTypeLabel, chipType } from '@/features/auction/auctionTypes'
import { useAuthStore } from '@/features/auth/store'
import { publicPageApi } from '@/features/settings/publicPageApi'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'
import HistoryRow from './HistoryRow.vue'

/** /history: the streamer's ended auctions, newest first (M1-08; private in M1). */
const { t } = useI18n()
const fmt = useFormat()
const router = useRouter()
const settingsStore = useSettingsStore()
/**
 * Hide amounts covers history too (product owner): amounts and chances are masked while the
 * setting is on, and until the settings are known, so a blind auction never flashes its numbers.
 */
const hideAmounts = computed(() => settingsStore.effectiveHideAmounts)

/** Cards with everything on them; narrower, rows of name, winner and date (PG-11). */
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
        <ASkeleton v-for="n in 4" :key="n" shape="block" height="88px" />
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
        <ul v-if="!wide" class="history__rows" :aria-label="t('history.listLabel')">
          <HistoryRow
            v-for="item in items"
            :key="item.id"
            :item="item"
            :hide-amounts="hideAmounts"
            :handle="handle"
            :busy="visibilityBusy.has(item.id)"
            @hide="(hidden) => setHidden(item, hidden)"
          />
        </ul>
        <ul v-else class="history__list" :aria-label="t('history.listLabel')">
          <li v-for="item in items" :key="item.id" class="history__item" data-test="history-item">
            <div class="history__main">
              <h2 class="history__name">
                <RouterLink
                  :to="{ name: 'history-result', params: { id: item.id } }"
                  class="history__link"
                  >{{ item.name }}</RouterLink
                >
              </h2>
              <p class="history__meta">
                <AChip :type="chipType(item.type)">{{
                  auctionTypeLabel(item.type, item.typeLabel, t)
                }}</AChip>
                <span v-if="item.endedAt" class="a-num">{{
                  t('history.endedAt', { date: fmt.dateTime(item.endedAt) })
                }}</span>
              </p>
            </div>
            <div class="history__result">
              <p class="history__winner">
                <template v-if="item.winner?.lotName">
                  {{
                    hideAmounts
                      ? t('history.winnerHidden', { name: item.winner.lotName })
                      : t('history.winner', {
                          name: item.winner.lotName,
                          amount: fmt.num(item.winner.total),
                        })
                  }}
                </template>
                <template v-else>{{ t('history.noWinner') }}</template>
              </p>
              <p v-if="item.winner?.lotName" class="history__counts" data-test="history-method">
                {{ methodText(item.winner.method, t)
                }}<template v-if="!hideAmounts && winnerChances(item.winner)">
                  ·
                  <span class="a-num">{{
                    t('history.chance', {
                      chance: fmt.pct(winnerChances(item.winner)?.chance ?? 0),
                    })
                  }}</span></template
                >
              </p>
              <p class="history__counts a-num">
                {{
                  t('history.counts', {
                    lots: fmt.count('lots', item.lotCount ?? 0),
                    bids: fmt.count('bids', item.bidCount ?? 0),
                    total: fmt.amount(item.total ?? 0, hideAmounts),
                  })
                }}
              </p>
            </div>
            <div class="history__public">
              <ASwitch
                :model-value="Boolean(item.hidden)"
                :label="t('history.publicHidden')"
                :disabled="visibilityBusy.has(item.id)"
                :data-test="`history-hidden-${item.id}`"
                @update:model-value="(value: boolean) => setHidden(item, value)"
              />
              <a
                v-if="handle && !item.hidden"
                :href="`/@${handle}/auctions/${item.id}`"
                target="_blank"
                rel="noopener"
                class="history__public-link"
                data-test="history-public-link"
                >{{ t('history.viewPublic') }}</a
              >
            </div>
          </li>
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
  max-width: 960px;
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

.history__item {
  position: relative;
  display: grid;
  gap: var(--space-3) var(--space-6);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.history__item:hover {
  box-shadow: var(--shadow-2);
}

.history__main {
  min-width: 0;
}

.history__name {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.history__link {
  color: var(--color-text);
  text-decoration: none;
}

/* The whole card is clickable; the link stays the only focus stop. */
.history__link::after {
  content: '';
  position: absolute;
  inset: 0;
  border-radius: inherit;
}

.history__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-1-5);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.history__winner {
  font-weight: var(--font-weight-medium);
}

.history__counts {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.history__more {
  align-self: center;
}

/* Above the card's link overlay, so the switch and the link get the clicks. */
.history__public {
  position: relative;
  z-index: var(--z-raised);
  grid-column: 1 / -1;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2) var(--space-4);
  padding-top: var(--space-3);
  border-top: var(--border-width) solid var(--color-border);
}

.history__public-link {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-sm);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

/* Side by side only where both fit; below that the result stands under the title, both from the
   same edge. */
@media (min-width: 1024px) {
  .history__item {
    grid-template-columns: minmax(0, 1fr) fit-content(55%);
    align-items: center;
  }

  .history__result {
    text-align: right;
  }
}
</style>
