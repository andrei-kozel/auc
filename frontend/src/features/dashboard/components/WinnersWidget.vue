<script setup lang="ts">
import { ref, shallowRef, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { ABanner, AButton, AChip, ASkeleton } from '@/shared/ui'
import type { WinnerRow } from '@/shared/api/generated/dto'
import { useFormat } from '@/shared/i18n/format'
import { methodText } from '@/shared/lib/winnerMethod'
import { auctionTypeLabel, chipType } from '@/features/auction/auctionTypes'
import { dashboardApi } from '../api'
import type { DashboardFilter } from '../range'
import { useRequest } from '../useRequest'
import { useShowMore } from '../useShowMore'

/**
 * Winners of the filter, newest first, ten at first; the server sends 50 at a time. The streamer's rows link to the result
 * in History; a moderator has no History of this streamer.
 */
const props = defineProps<{ filter: DashboardFilter; linkResults: boolean }>()
const { t } = useI18n()
const fmt = useFormat()

const items = shallowRef<WinnerRow[]>([])
const cursor = ref<string>()
const moreLoading = ref(false)
const moreFailed = ref(false)

const { data, error, loading, reload } = useRequest(
  (signal) => dashboardApi.winners(props.filter, undefined, signal),
  () => props.filter,
)
watch(data, (page) => {
  items.value = page?.items ?? []
  cursor.value = page?.nextCursor
  moreFailed.value = false
})

const list = useTemplateRef<HTMLElement>('list')
const { visible, hidden, showMore } = useShowMore(
  () => items.value,
  () => data.value,
)

async function more() {
  if (hidden.value) return showMore(list.value)
  if (!cursor.value || moreLoading.value || loading.value) return
  const filter = props.filter
  moreLoading.value = true
  moreFailed.value = false
  try {
    const page = await dashboardApi.winners(filter, cursor.value)
    if (filter !== props.filter) return
    items.value = [...items.value, ...page.items]
    cursor.value = page.nextCursor
    await showMore(list.value)
  } catch {
    moreFailed.value = true
  } finally {
    moreLoading.value = false
  }
}
</script>

<template>
  <section class="winners" data-test="dashboard-winners" :aria-busy="loading">
    <h2 class="winners__title">{{ t('dashboard.winners.title') }}</h2>
    <ABanner v-if="error" tone="danger">
      {{ t('dashboard.partFailed') }}
      <template #actions>
        <AButton variant="secondary" size="sm" @click="reload">{{ t('common.retry') }}</AButton>
      </template>
    </ABanner>
    <div v-else-if="loading && !data" class="winners__loading">
      <ASkeleton v-for="n in 3" :key="n" shape="block" height="56px" />
    </div>
    <p v-else-if="!items.length" class="winners__empty">{{ t('dashboard.winners.empty') }}</p>
    <template v-else>
      <ul ref="list" class="winners__list">
        <li
          v-for="row in visible"
          :key="row.auctionId"
          class="winner"
          tabindex="-1"
          data-test="winner-row"
        >
          <span class="winner__lot" data-testid="truncation-check">{{ row.lotName }}</span>
          <span class="winner__meta">
            <RouterLink
              v-if="linkResults"
              :to="{ name: 'history-result', params: { id: row.auctionId } }"
              class="winner__auction"
              >{{ row.auctionName }}</RouterLink
            >
            <span v-else class="winner__auction">{{ row.auctionName }}</span>
            <AChip :type="chipType(row.type)" data-test="winner-type">{{
              auctionTypeLabel(row.type, row.typeLabel, t)
            }}</AChip>
          </span>
          <span class="winner__facts">
            <span>{{ methodText(row.method, t) }}</span>
            <span v-if="row.chanceBp !== undefined" class="winner__chance">
              {{ t('dashboard.winners.chance', { p: fmt.pct(row.chanceBp / 100) }) }}
            </span>
            <span class="winner__points">{{
              t('dashboard.points', { n: fmt.num(row.total) })
            }}</span>
            <span class="winner__date">{{ fmt.date(row.endedAt) }}</span>
          </span>
        </li>
      </ul>
      <ABanner v-if="moreFailed" tone="danger">{{ t('dashboard.partFailed') }}</ABanner>
      <AButton
        v-if="hidden || cursor"
        variant="secondary"
        :loading="moreLoading"
        data-test="winners-more"
        @click="more"
        >{{ t('dashboard.showMore') }}</AButton
      >
    </template>
  </section>
</template>

<style scoped>
.winners {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.winners__title {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.winners__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.winners__empty {
  color: var(--color-text-2);
}

.winners__list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.winner {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-2-5) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.winner__lot {
  font-weight: var(--font-weight-semibold);
  overflow-wrap: anywhere;
}

.winner__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.winner__auction {
  color: var(--color-text-2);
  overflow-wrap: anywhere;
}

a.winner__auction {
  display: inline-flex;
  align-items: center;
  min-height: 44px;
  color: var(--color-text);
}

.winner__facts {
  display: flex;
  flex-wrap: wrap;
  gap: 0 var(--space-3);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

@media (min-width: 900px) and (pointer: fine) {
  a.winner__auction {
    min-height: var(--control-height-xs);
  }
}

/* One line a winner, in columns (DT-11): lot, auction, type, how, chance, points, date. */
@media (min-width: 1100px) {
  .winners__list {
    display: grid;
    grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr) max-content repeat(4, max-content);
    column-gap: var(--space-5);
  }

  .winner {
    display: grid;
    grid-column: 1 / -1;
    grid-template-columns: inherit;
    grid-template-columns: subgrid;
    gap: 0 var(--space-5);
    align-items: center;
    padding: var(--space-1-5) 0;
  }

  .winner__meta > .a-chip {
    justify-self: start;
    max-width: 180px;
  }

  .winner__meta,
  .winner__facts {
    display: contents;
  }

  .winner__facts > span {
    color: var(--color-text-2);
    font-size: var(--font-size-md);
  }

  .winner__chance {
    grid-column: 5;
  }

  .winner__facts > .winner__points {
    grid-column: 6;
    color: var(--color-text);
    font-variant-numeric: tabular-nums;
    text-align: end;
  }

  .winner__date {
    grid-column: 7;
  }
}
</style>
