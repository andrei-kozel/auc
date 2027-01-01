<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import {
  AAvatar,
  ABackLink,
  ABadge,
  ABanner,
  AButton,
  AEmptyState,
  APageTitle,
  ASkeleton,
  ASourceBadge,
} from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeNotFound, CodePlanRequired, type ViewerBid } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useFormat } from '@/shared/i18n/format'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'
import AppShell from '@/features/shell/AppShell.vue'
import { sourceLabel } from '@/features/auction/sources'
import { dashboardApi } from './api'
import { useRequest } from './useRequest'

/**
 * `/dashboard/viewers/:participantId` (M5-06): one viewer of the streamer over all time, ended
 * auctions only (m5-design §5.3). Bids newest first, 50 at a time; a message older than 12
 * months reads "Message deleted after 12 months". From 900 px a bid is one line of columns, and
 * says only what is not said already (DT-16): a message that is the lot's name again, and the
 * source of a viewer whose bids all come from there, are left out.
 */
const props = defineProps<{ participantId: string }>()
const { t } = useI18n()
const fmt = useFormat()
const wide = useMediaQuery('(min-width: 900px)')

const profile = useRequest(
  (signal) => dashboardApi.viewer(props.participantId, undefined, signal),
  () => props.participantId,
)

const items = shallowRef<ViewerBid[]>([])
const cursor = ref<string>()
const moreLoading = ref(false)
const moreFailed = ref(false)
watch(profile.data, (page) => {
  items.value = page?.items ?? []
  cursor.value = page?.nextCursor
  moreFailed.value = false
})

async function more() {
  if (!cursor.value || moreLoading.value || profile.loading.value) return
  const id = props.participantId
  moreLoading.value = true
  moreFailed.value = false
  try {
    const page = await dashboardApi.viewer(id, cursor.value)
    if (id !== props.participantId) return
    items.value = [...items.value, ...page.items]
    cursor.value = page.nextCursor
  } catch {
    moreFailed.value = true
  } finally {
    moreLoading.value = false
  }
}

const same = (a: string, b: string) => a.trim().toLowerCase() === b.trim().toLowerCase()
/** What the viewer wrote, unless the lot's name in the same line says it. */
const messageOf = (bid: ViewerBid) =>
  wide.value && bid.message && same(bid.message, bid.lotName) ? undefined : bid.message
/** The source stands beside the viewer's name; on a bid only when it is another one. */
const showSource = (bid: ViewerBid) => !wide.value || bid.source !== profile.data.value?.source

const failure = computed(() => {
  const error = profile.error.value
  if (!error) return undefined
  if (isApiError(error, CodeNotFound)) return 'notFound'
  if (isApiError(error, CodePlanRequired)) return 'plan'
  return 'other'
})
</script>

<template>
  <AppShell>
    <div class="viewer">
      <ABackLink
        :to="{ name: 'dashboard' }"
        :label="t('dashboard.viewer.back')"
        data-test="viewer-back"
      />

      <AEmptyState
        v-if="failure === 'notFound'"
        icon="user"
        :title="t('dashboard.viewer.notFoundTitle')"
        :description="t('dashboard.viewer.notFoundBody')"
        :heading-level="1"
        data-test="viewer-not-found"
      />
      <AEmptyState
        v-else-if="failure === 'plan'"
        icon="lock"
        tone="accent"
        :title="t('dashboard.plan.title')"
        :description="t('dashboard.plan.body')"
        :heading-level="1"
        data-test="dashboard-plan"
      />
      <ABanner v-else-if="failure" tone="danger" data-test="viewer-error">
        {{ apiErrorMessage(profile.error.value, t) }}
        <template #actions>
          <AButton variant="secondary" size="sm" @click="profile.reload">{{
            t('common.retry')
          }}</AButton>
        </template>
      </ABanner>
      <div
        v-else-if="!profile.data.value"
        class="viewer__loading"
        :aria-label="t('dashboard.viewer.loading')"
        aria-busy="true"
      >
        <ASkeleton shape="text" width="40%" height="36px" />
        <ASkeleton v-for="n in 4" :key="n" shape="block" height="64px" />
      </div>

      <template v-else>
        <header class="viewer__head">
          <AAvatar :name="profile.data.value.nickname" size="lg" tone="soft" decorative />
          <div class="viewer__who">
            <APageTitle data-testid="truncation-check" data-test="viewer-nickname">{{
              profile.data.value.nickname
            }}</APageTitle>
            <p class="viewer__meta">
              <ASourceBadge
                :source="profile.data.value.source"
                :label="sourceLabel(profile.data.value.source, t)"
              />
              <span v-if="profile.data.value.firstBidAt">{{
                t('dashboard.viewer.since', { date: fmt.date(profile.data.value.firstBidAt) })
              }}</span>
              <span v-if="profile.data.value.lastBidAt">{{
                t('dashboard.viewer.lastBid', { date: fmt.date(profile.data.value.lastBidAt) })
              }}</span>
            </p>
          </div>
        </header>
        <ABanner v-if="profile.data.value.erased" tone="info" data-test="viewer-erased">
          {{ t('dashboard.viewer.erased') }}
        </ABanner>

        <dl class="viewer__kpis">
          <div class="viewer__kpi">
            <dt>{{ t('dashboard.viewers.amount') }}</dt>
            <dd data-test="viewer-amount" data-testid="truncation-check">
              {{ fmt.num(profile.data.value.amount) }}
            </dd>
          </div>
          <div class="viewer__kpi">
            <dt>{{ t('dashboard.viewers.bids') }}</dt>
            <dd>{{ fmt.num(profile.data.value.bids) }}</dd>
          </div>
          <div class="viewer__kpi">
            <dt>{{ t('dashboard.viewers.auctions') }}</dt>
            <dd>{{ fmt.num(profile.data.value.auctions) }}</dd>
          </div>
          <div class="viewer__kpi">
            <dt>{{ t('dashboard.viewers.wins') }}</dt>
            <dd>{{ fmt.num(profile.data.value.wins) }}</dd>
          </div>
        </dl>

        <section class="viewer__bids">
          <h2 class="viewer__h2">{{ t('dashboard.viewer.bids') }}</h2>
          <p class="viewer__note" data-test="viewer-ended-only">
            {{ t('dashboard.viewer.endedOnly') }}
          </p>
          <p v-if="!items.length" class="viewer__note">{{ t('dashboard.viewer.empty') }}</p>
          <ul v-else class="viewer__list">
            <li
              v-for="(bid, index) in items"
              :key="`${bid.auctionId}:${bid.createdAt}:${index}`"
              class="bid"
              data-test="viewer-bid"
            >
              <div class="bid__top">
                <span class="bid__lot">
                  <span class="bid__number">{{
                    t('dashboard.viewer.lot', { number: bid.lotNumber })
                  }}</span>
                  {{ bid.lotName }}
                </span>
                <span class="bid__amount">{{
                  t('dashboard.points', { n: fmt.num(bid.amount) })
                }}</span>
              </div>
              <p v-if="messageOf(bid)" class="bid__message" data-test="bid-message">
                {{ messageOf(bid) }}
              </p>
              <p
                v-else-if="bid.messageExpired"
                class="bid__message bid__message--gone"
                data-test="bid-expired"
              >
                {{ t('dashboard.viewer.messageExpired') }}
              </p>
              <div class="bid__meta">
                <span class="bid__where">
                  <RouterLink
                    :to="{ name: 'history-result', params: { id: bid.auctionId } }"
                    class="bid__auction"
                    >{{ bid.auctionName }}</RouterLink
                  >
                  <ABadge v-if="bid.auctionHidden" tone="neutral" size="sm">{{
                    t('dashboard.viewer.hidden')
                  }}</ABadge>
                  <ASourceBadge
                    v-if="showSource(bid)"
                    :source="bid.source"
                    :label="sourceLabel(bid.source, t)"
                  />
                </span>
                <span class="bid__date">{{ fmt.dateTime(bid.createdAt) }}</span>
              </div>
            </li>
          </ul>
          <ABanner v-if="moreFailed" tone="danger">{{ t('dashboard.viewer.moreFailed') }}</ABanner>
          <AButton
            v-if="cursor"
            variant="secondary"
            :loading="moreLoading"
            data-test="viewer-more"
            @click="more"
            >{{ t('dashboard.viewer.more') }}</AButton
          >
        </section>
      </template>
    </div>
  </AppShell>
</template>

<style scoped>
.viewer {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  min-width: 0;
}

.viewer__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.viewer__head {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
}

.viewer__who {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.viewer__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-3);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.viewer__kpis {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 140px), 1fr));
  gap: var(--space-3);
  margin: 0;
}

.viewer__kpi {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.viewer__kpi dt {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.viewer__kpi dd {
  margin: 0;
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-semibold);
  font-variant-numeric: tabular-nums;
}

/* Two tiles in a row at 360 px: ten digits fit at this size. */
@media (max-width: 480px) {
  .viewer__kpi dd {
    font-size: var(--font-size-2xl);
    overflow-wrap: anywhere;
  }
}

.viewer__bids {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.viewer__h2 {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.viewer__note {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.viewer__list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.bid {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-3) 0;
  border-top: var(--border-width) solid var(--color-border);
}

.bid__top {
  display: flex;
  justify-content: space-between;
  gap: var(--space-3);
}

.bid__lot {
  min-width: 0;
  font-weight: var(--font-weight-semibold);
  overflow-wrap: anywhere;
}

.bid__number {
  margin-right: var(--space-1);
  color: var(--color-text-2);
  font-weight: var(--font-weight-regular);
}

.bid__amount {
  flex: 0 0 auto;
  font-variant-numeric: tabular-nums;
  font-weight: var(--font-weight-semibold);
}

.bid__message {
  color: var(--color-text);
  overflow-wrap: anywhere;
  white-space: pre-line;
}

.bid__message--gone {
  color: var(--color-text-3);
}

.bid__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-3);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.bid__auction {
  display: inline-flex;
  align-items: center;
  min-height: 44px;
  color: var(--color-text);
  overflow-wrap: anywhere;
}

.bid__where {
  display: contents;
}

/* One line in columns: lot, auction, date, points; what the viewer wrote is under it. */
@media (min-width: 900px) {
  .viewer__list {
    display: grid;
    grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr) max-content max-content;
  }

  .bid {
    display: grid;
    grid-column: 1 / -1;
    grid-template-columns: inherit;
    grid-template-columns: subgrid;
    gap: 0 var(--space-5);
    align-items: center;
    padding: var(--space-1-5) 0;
  }

  .bid__top {
    display: contents;
  }

  .bid__amount {
    grid-area: 1 / 4;
    text-align: end;
  }

  .bid__meta {
    display: grid;
    grid-area: 1 / 2 / auto / span 2;
    grid-template-columns: inherit;
    grid-template-columns: subgrid;
    font-size: var(--font-size-md);
  }

  .bid__where {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--space-1) var(--space-2);
    min-width: 0;
  }

  .bid__message {
    grid-column: 1 / -1;
    color: var(--color-text-2);
    font-size: var(--font-size-md);
  }
}

@media (min-width: 900px) and (pointer: fine) {
  .bid__auction {
    min-height: var(--control-height-xs);
  }
}
</style>
