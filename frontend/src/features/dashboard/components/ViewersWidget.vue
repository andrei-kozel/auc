<script setup lang="ts">
import { computed, ref, useTemplateRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import {
  AAvatar,
  ABanner,
  AButton,
  ASelect,
  ASkeleton,
  ASourceBadge,
  ATable,
  ATd,
  ATh,
  ATr,
} from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import { sourceLabel } from '@/features/auction/sources'
import { dashboardApi, type ViewerSort } from '../api'
import type { DashboardFilter } from '../range'
import { useRequest } from '../useRequest'
import { useShowMore } from '../useShowMore'

/**
 * Most active viewers (≤ 100, ten at first) with a sort. The streamer's rows link to the viewer profile; a
 * moderator's rows carry no participant id and do not (PD5-6).
 */
const props = defineProps<{ filter: DashboardFilter }>()
const { t } = useI18n()
const fmt = useFormat()
const sort = ref<ViewerSort>('amount')

const { data, error, loading, reload } = useRequest(
  (signal) => dashboardApi.viewers(props.filter, sort.value, signal),
  () => [props.filter, sort.value],
)

const rows = useTemplateRef<HTMLElement>('rows')
const { visible, hidden, showMore } = useShowMore(
  () => data.value?.items ?? [],
  () => data.value,
)

const sorts = computed(() =>
  (['amount', 'bids', 'auctions', 'wins'] as const).map((value) => ({
    value,
    label: t(`dashboard.viewers.${value}`),
  })),
)
</script>

<template>
  <section class="viewers" data-test="dashboard-viewers" :aria-busy="loading">
    <header class="viewers__head">
      <h2 class="viewers__title">{{ t('dashboard.viewers.title') }}</h2>
      <ASelect
        v-model="sort"
        :options="sorts"
        :label="t('dashboard.viewers.sort')"
        size="sm"
        class="viewers__sort"
        data-test="viewers-sort"
      />
    </header>
    <ABanner v-if="error" tone="danger">
      {{ t('dashboard.partFailed') }}
      <template #actions>
        <AButton variant="secondary" size="sm" @click="reload">{{ t('common.retry') }}</AButton>
      </template>
    </ABanner>
    <div v-else-if="loading && !data" class="viewers__loading">
      <ASkeleton v-for="n in 5" :key="n" shape="block" height="40px" />
    </div>
    <p v-else-if="data && !data.items.length" class="viewers__empty">
      {{ t('dashboard.viewers.empty') }}
    </p>
    <ATable
      v-else-if="data"
      :caption="t('dashboard.viewers.title')"
      hide-caption
      density="compact"
      min-width="640px"
    >
      <thead>
        <tr>
          <ATh>{{ t('dashboard.viewers.viewer') }}</ATh>
          <ATh align="end" width="88px">{{ t('dashboard.viewers.amount') }}</ATh>
          <ATh align="end" width="88px">{{ t('dashboard.viewers.bids') }}</ATh>
          <ATh align="end" width="88px">{{ t('dashboard.viewers.auctions') }}</ATh>
          <ATh align="end" width="88px">{{ t('dashboard.viewers.wins') }}</ATh>
          <ATh width="150px">{{ t('dashboard.viewers.streak') }}</ATh>
        </tr>
      </thead>
      <tbody ref="rows">
        <ATr
          v-for="(viewer, index) in visible"
          :key="viewer.participantId ?? `${viewer.source}:${viewer.nickname}:${index}`"
          tabindex="-1"
          data-test="viewer-row"
        >
          <ATd>
            <span class="viewers__who">
              <AAvatar :name="viewer.nickname" size="sm" tone="soft" decorative />
              <RouterLink
                v-if="viewer.participantId"
                :to="{ name: 'dashboard-viewer', params: { participantId: viewer.participantId } }"
                class="viewers__name"
                data-test="viewer-link"
                >{{ viewer.nickname }}</RouterLink
              >
              <span v-else class="viewers__name" data-test="viewer-name">{{
                viewer.nickname
              }}</span>
              <ASourceBadge :source="viewer.source" :label="sourceLabel(viewer.source, t)" />
            </span>
          </ATd>
          <ATd numeric>{{ fmt.num(viewer.amount) }}</ATd>
          <ATd numeric>{{ fmt.num(viewer.bids) }}</ATd>
          <ATd numeric>{{ fmt.num(viewer.auctions) }}</ATd>
          <ATd numeric>{{ fmt.num(viewer.wins) }}</ATd>
          <ATd muted>
            <span class="viewers__streak">
              {{
                t('dashboard.viewers.streakValue', {
                  current: fmt.num(viewer.currentStreak),
                  longest: fmt.num(viewer.longestStreak),
                })
              }}
            </span>
          </ATd>
        </ATr>
      </tbody>
    </ATable>
    <AButton v-if="hidden" variant="secondary" data-test="viewers-more" @click="showMore(rows)">{{
      t('dashboard.showMore')
    }}</AButton>
  </section>
</template>

<style scoped>
.viewers {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.viewers__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}

.viewers__title {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.viewers__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.viewers__empty {
  color: var(--color-text-2);
}

.viewers__sort {
  min-width: 160px;
}

.viewers__who {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-weight: var(--font-weight-semibold);
}

.viewers__name {
  /* Long nicknames wrap, but never narrower than this: the table scrolls instead. */
  min-width: 14ch;
  overflow-wrap: anywhere;
}

.viewers__streak {
  white-space: nowrap;
}

a.viewers__name {
  display: inline-flex;
  align-items: center;
  min-height: 44px;
  color: var(--color-text);
}
</style>
