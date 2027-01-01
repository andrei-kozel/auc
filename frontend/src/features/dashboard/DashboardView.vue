<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABanner, AButton, AEmptyState, APageTitle, ASkeleton } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeForbidden, CodeNotFound, CodePlanRequired } from '@/shared/api/generated/dto'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { useFormat } from '@/shared/i18n/format'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'
import AppShell from '@/features/shell/AppShell.vue'
import ModerationFrame from '@/features/moderation/components/ModerationFrame.vue'
import ModTabs from '@/features/moderation/components/ModTabs.vue'
import { useModerationStore } from '@/features/moderation/store'
import { useAuthStore } from '@/features/auth/store'
import { dashboardApi } from './api'
import {
  parseDay,
  presetDays,
  toFilter,
  type Bucket,
  type DayRange,
  type RangePreset,
} from './range'
import { useRequest } from './useRequest'
import DashboardFilters from './components/DashboardFilters.vue'
import KpiCards from './components/KpiCards.vue'
import AuctionsChart from './components/AuctionsChart.vue'
import ActivityPanel from './components/ActivityPanel.vue'
import ViewersWidget from './components/ViewersWidget.vue'
import LotsWidget from './components/LotsWidget.vue'
import WinnersWidget from './components/WinnersWidget.vue'
import ViewerSearch from './components/ViewerSearch.vue'

/**
 * `/dashboard` (M5-05): the streamer's figures over ended auctions (m5-design §5). With
 * `handle` it is `/mod/:handle/dashboard`: the same figures of a streamer the user moderates
 * with View amounts (`?streamer=`), without viewer profiles, search or links to History.
 * Below 900 px the numbers follow the title and one row of filters; what explains them and the
 * search for a viewer come after them (PG-12).
 */
const props = defineProps<{ handle?: string }>()

const { t } = useI18n()
const fmt = useFormat()
const auth = useAuthStore()
const moderation = useModerationStore()

/** Room for the explanation and the search next to the title. */
const wide = useMediaQuery('(min-width: 900px)')

const moderator = computed(() => props.handle !== undefined)
const handleKey = computed(() => props.handle?.toLowerCase())
const streamerName = computed(() => {
  if (!handleKey.value) return auth.me?.user.displayName ?? ''
  return moderation.byHandle(handleKey.value)?.streamerName ?? `@${handleKey.value}`
})

const lead = computed(() =>
  moderator.value
    ? t('dashboard.leadModerator', { name: streamerName.value })
    : t('dashboard.lead'),
)

const preset = ref<RangePreset>('90d')
const range = ref<DayRange>(presetDays('90d'))
const type = ref('')
const bucket = ref<Bucket>('week')
const period = computed(() =>
  [range.value.from, range.value.to].map((day) => fmt.date(parseDay(day)!)).join(' – '),
)
const filter = computed(() => toFilter(range.value, type.value, handleKey.value))

const summary = useRequest(
  (signal) => dashboardApi.summary(filter.value, bucket.value, signal),
  () => [filter.value, bucket.value],
)

/** Failures that end the page (no widget can load either). */
const gate = computed(() => {
  const error = summary.error.value
  if (isApiError(error, CodePlanRequired)) return 'plan'
  if (isApiError(error, CodeForbidden)) return 'forbidden'
  if (isApiError(error, CodeNotFound)) return 'notFound'
  return undefined
})

onMounted(() => {
  if (moderator.value) void moderation.ensureLoaded().catch(() => {})
})
</script>

<template>
  <component :is="moderator ? ModerationFrame : AppShell" :wide="moderator">
    <div class="dash" :class="{ 'dash--moderator': moderator }">
      <ModTabs v-if="handleKey" :handle="handleKey" current="dashboard" />
      <header class="dash__head">
        <div class="dash__intro">
          <APageTitle data-testid="truncation-check">{{ t('dashboard.title') }}</APageTitle>
          <p v-if="!gate" class="dash__period a-num" data-test="dashboard-period">{{ period }}</p>
          <p v-if="wide || gate" class="dash__lead">{{ lead }}</p>
        </div>
        <ViewerSearch v-if="wide && !moderator && !gate" class="dash__search" />
      </header>

      <AEmptyState
        v-if="gate === 'plan'"
        icon="lock"
        tone="accent"
        :title="t('dashboard.plan.title')"
        :description="
          moderator
            ? t('dashboard.plan.bodyModerator', { name: streamerName })
            : t('dashboard.plan.body')
        "
        :heading-level="2"
        data-test="dashboard-plan"
      />
      <AEmptyState
        v-else-if="gate === 'forbidden'"
        icon="shield"
        :title="t('dashboard.forbidden.title')"
        :description="t('dashboard.forbidden.body', { name: streamerName })"
        :heading-level="2"
        data-test="dashboard-forbidden"
      />
      <AEmptyState
        v-else-if="gate === 'notFound'"
        icon="search"
        :title="t('dashboard.notFound.title')"
        :description="t('dashboard.notFound.body')"
        :heading-level="2"
        data-test="dashboard-not-found"
      />
      <template v-else>
        <DashboardFilters v-model:range="range" v-model:type="type" v-model:preset="preset" />

        <ABanner v-if="summary.error.value" tone="danger" data-test="dashboard-error">
          {{ t('dashboard.loadFailed') }} {{ apiErrorMessage(summary.error.value, t) }}
          <template #actions>
            <AButton variant="secondary" size="sm" @click="summary.reload">{{
              t('common.retry')
            }}</AButton>
          </template>
        </ABanner>
        <div
          v-else-if="!summary.data.value"
          class="dash__loading"
          :aria-label="t('dashboard.loading')"
          aria-busy="true"
          data-test="dashboard-loading"
        >
          <ASkeleton v-for="n in 4" :key="n" shape="block" height="96px" />
        </div>
        <template v-else>
          <KpiCards :summary="summary.data.value" :aria-busy="summary.loading.value" />
          <p class="dash__help">
            <template v-if="!wide">{{ lead }}{{ ' ' }}</template
            >{{ t('dashboard.help') }}
          </p>
          <div class="dash__row dash__row--top">
            <AuctionsChart v-model:bucket="bucket" :series="summary.data.value.auctions.series" />
            <ActivityPanel :activity="summary.data.value.activity" :range="range" />
          </div>
        </template>

        <!-- Loads at the same time, but shows after what is above it: else it would be pushed down. -->
        <div v-show="summary.data.value || summary.error.value" class="dash__row">
          <div class="dash__column">
            <ViewerSearch v-if="!wide && !moderator" />
            <ViewersWidget :filter="filter" />
          </div>
          <div class="dash__column">
            <LotsWidget :filter="filter" />
          </div>
          <WinnersWidget class="dash__all" :filter="filter" :link-results="!moderator" />
        </div>
      </template>
    </div>
  </component>
</template>

<style scoped>
.dash {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  min-width: 0;
}

/* As wide as the streamer's own (DT-11), from the same edge. */
.dash--moderator {
  max-width: var(--layout-max-width);
}

@media (max-width: 899px) {
  .dash--moderator {
    max-width: 720px;
    margin: 0 auto;
  }
}

.dash__head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  justify-content: space-between;
  gap: var(--space-4);
}

.dash__intro {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.dash__period {
  font-weight: var(--font-weight-medium);
}

.dash__lead,
.dash__help {
  color: var(--color-text-2);
}

.dash__help {
  font-size: var(--font-size-sm);
}

.dash__search {
  flex: 0 1 320px;
}

/* The search stands beside the title: a long lead takes a second line instead. */
@media (min-width: 900px) {
  .dash__head {
    flex-wrap: nowrap;
  }

  .dash__search {
    flex-shrink: 0;
  }
}

.dash__loading {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 140px), 1fr));
  gap: var(--space-4);
}

.dash__row {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: var(--space-5);
}

.dash__column {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  min-width: 0;
}

.dash__all {
  grid-column: 1 / -1;
}

@media (min-width: 1100px) {
  .dash__row {
    grid-template-columns: minmax(0, 3fr) minmax(0, 2fr);
    align-items: start;
  }

  /* The chart is as high as what stands beside it. */
  .dash__row--top {
    align-items: stretch;
  }
}

@media (max-width: 640px) {
  .dash {
    gap: var(--space-3);
  }
}
</style>
