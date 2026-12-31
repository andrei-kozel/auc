<script setup lang="ts">
import { computed, ref, useTemplateRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABanner, AButton, ASelect, ASkeleton, ATabs } from '@/shared/ui'
import { BuiltinAuctionTypes, type BuiltinAuctionType } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { dashboardApi, type LotSort } from '../api'
import type { DashboardFilter } from '../range'
import { useRequest } from '../useRequest'
import { useShowMore } from '../useShowMore'

/** Most popular lots of one lot type (≤ 50, ten at first), "same lot" grouped by the server. */
const props = defineProps<{ filter: DashboardFilter }>()
const { t } = useI18n()
const fmt = useFormat()
const lotType = ref<BuiltinAuctionType>('games')
const sort = ref<LotSort>('auctions')

const { data, error, loading, reload } = useRequest(
  (signal) => dashboardApi.lots(props.filter, lotType.value, sort.value, signal),
  () => [props.filter, lotType.value, sort.value],
)

/** The section: the list itself is replaced with every tab. */
const root = useTemplateRef<HTMLElement>('root')
const { visible, hidden, showMore } = useShowMore(
  () => data.value?.items ?? [],
  () => data.value,
)

const tabs = computed(() =>
  BuiltinAuctionTypes.map((id) => ({ id, label: t(`auctionTypes.${id}`) })),
)
const sorts = computed(() =>
  (
    [
      ['auctions', 'byAuctions'],
      ['bidders', 'byBidders'],
      ['amount', 'byAmount'],
      ['wins', 'byWins'],
    ] as const
  ).map(([value, key]) => ({ value, label: t(`dashboard.lots.${key}`) })),
)
</script>

<template>
  <section ref="root" class="lots" data-test="dashboard-lots" :aria-busy="loading">
    <h2 class="lots__title">{{ t('dashboard.lots.title') }}</h2>
    <ATabs v-model="lotType" :tabs="tabs" :label="t('dashboard.lots.types')">
      <template v-for="tab in tabs" #[tab.id] :key="tab.id">
        <div v-if="tab.id === lotType" class="lots__body">
          <ASelect
            v-model="sort"
            :options="sorts"
            :label="t('dashboard.lots.sort')"
            size="sm"
            class="lots__sort"
            data-test="lots-sort"
          />
          <ABanner v-if="error" tone="danger">
            {{ t('dashboard.partFailed') }}
            <template #actions>
              <AButton variant="secondary" size="sm" @click="reload">{{
                t('common.retry')
              }}</AButton>
            </template>
          </ABanner>
          <div v-else-if="loading && !data" class="lots__loading">
            <ASkeleton v-for="n in 4" :key="n" shape="block" height="48px" />
          </div>
          <p v-else-if="data && !data.items.length" class="lots__empty">
            {{ t('dashboard.lots.empty') }}
          </p>
          <ol v-else-if="data" class="lots__list">
            <li
              v-for="(lot, index) in visible"
              :key="lot.key"
              class="lot"
              tabindex="-1"
              data-test="lot-row"
            >
              <span class="lot__rank">{{ index + 1 }}</span>
              <span class="lot__main">
                <span class="lot__name" data-testid="truncation-check">{{ lot.name }}</span>
                <span class="lot__stats">
                  <span>{{
                    t('dashboard.lots.auctions', { n: fmt.num(lot.auctions) }, lot.auctions)
                  }}</span>
                  <span>{{
                    t('dashboard.lots.bidders', { n: fmt.num(lot.bidders) }, lot.bidders)
                  }}</span>
                  <span v-if="lot.wins">{{
                    t('dashboard.lots.wins', { n: fmt.num(lot.wins) }, lot.wins)
                  }}</span>
                </span>
              </span>
              <span class="lot__amount">{{
                t('dashboard.points', { n: fmt.num(lot.amount) })
              }}</span>
            </li>
          </ol>
          <AButton
            v-if="hidden"
            variant="secondary"
            data-test="lots-more"
            @click="showMore(root?.querySelector<HTMLElement>('.lots__list') ?? null)"
            >{{ t('dashboard.showMore') }}</AButton
          >
        </div>
      </template>
    </ATabs>
  </section>
</template>

<style scoped>
.lots {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.lots__title {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.lots__body {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding-top: var(--space-3);
}

.lots__sort {
  max-width: 220px;
}

.lots__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.lots__empty {
  color: var(--color-text-2);
}

.lots__list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.lot {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.lot__rank {
  flex: 0 0 var(--space-6);
  color: var(--color-text-2);
  font-weight: var(--font-weight-semibold);
}

.lot__main {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: var(--space-0-5);
  min-width: 0;
}

.lot__name {
  font-weight: var(--font-weight-semibold);
  overflow-wrap: anywhere;
}

.lot__stats {
  display: flex;
  flex-wrap: wrap;
  gap: 0 var(--space-3);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.lot__amount {
  flex: 0 0 auto;
  font-variant-numeric: tabular-nums;
  font-weight: var(--font-weight-semibold);
}
</style>
