<script setup lang="ts">
import { computed, onMounted, ref, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AChip, AInput, ASelect } from '@/shared/ui'
import { BuiltinAuctionTypes } from '@/shared/api/contract'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'
import { presetDays, rangeProblem, type DayRange, type RangePreset } from '../range'

/**
 * Period (presets or two dates) and auction type of the dashboard. A preset or a type applies
 * at once; custom dates apply with Show, after the same checks the server makes (≤ 366 days).
 * Both are on one line (DT-11); below 900 px the type is a list there (PG-12).
 */
const range = defineModel<DayRange>('range', { required: true })
const type = defineModel<string>('type', { required: true })
const preset = defineModel<RangePreset>('preset', { required: true })

const { t } = useI18n()
const wide = useMediaQuery('(min-width: 900px)')
const typeOptions = computed(() => [
  { value: '', label: t('dashboard.filters.allTypes') },
  ...BuiltinAuctionTypes.map((value) => ({
    value: value as string,
    label: t(`auctionTypes.${value}`),
  })),
])
const from = ref(range.value.from)
const to = ref(range.value.to)
const tried = ref(false)

const presets = computed(() =>
  (['30d', '90d', 'year', 'custom'] as const).map((value) => ({
    value,
    label: t(`dashboard.filters.presets.${value}`),
  })),
)

watch(preset, (next) => {
  tried.value = false
  if (next === 'custom') {
    from.value = range.value.from
    to.value = range.value.to
  } else {
    range.value = presetDays(next)
  }
})

/** The row slides: the period in force must not be the one out of sight. */
const chips = useTemplateRef('chips')
function showPreset() {
  const row = chips.value
  const chip = row?.querySelector<HTMLElement>('[aria-pressed="true"]')
  if (!row || !chip) return
  const from = chip.getBoundingClientRect().left - row.getBoundingClientRect().left
  row.scrollLeft += from - (row.clientWidth - chip.offsetWidth) / 2
}
onMounted(showPreset)
watch(preset, showPreset, { flush: 'post' })

const problem = computed(() => rangeProblem({ from: from.value, to: to.value }))
const problemText = computed(() =>
  tried.value && problem.value ? t(`dashboard.filters.${problem.value}`) : undefined,
)

function apply() {
  tried.value = true
  if (problem.value) return
  range.value = { from: from.value, to: to.value }
}
</script>

<template>
  <section class="filters" :aria-label="t('dashboard.filters.label')">
    <!-- Chips rather than a segmented control: four periods do not fit 360 px, so they slide. -->
    <div class="filters__top">
      <div
        ref="chips"
        class="filters__chips"
        role="group"
        :aria-label="t('dashboard.filters.period')"
        data-test="dashboard-preset"
      >
        <AChip
          v-for="option in presets"
          :key="option.value"
          :pressed="preset === option.value"
          @toggle="preset = option.value"
          >{{ option.label }}</AChip
        >
      </div>
      <div v-if="!wide" class="filters__type">
        <ASelect
          v-model="type"
          :label="t('dashboard.filters.types')"
          hide-label
          :options="typeOptions"
          data-test="dashboard-type"
        />
      </div>
      <div v-else class="filters__chips" role="group" :aria-label="t('dashboard.filters.types')">
        <AChip :pressed="type === ''" data-test="dashboard-type-all" @toggle="type = ''">{{
          t('dashboard.filters.allTypes')
        }}</AChip>
        <AChip
          v-for="value in BuiltinAuctionTypes"
          :key="value"
          :type="value"
          :pressed="type === value"
          :data-test="`dashboard-type-${value}`"
          @toggle="type = type === value ? '' : value"
          >{{ t(`auctionTypes.${value}`) }}</AChip
        >
      </div>
    </div>
    <form v-if="preset === 'custom'" class="filters__dates" novalidate @submit.prevent="apply">
      <div class="filters__date" data-test="dashboard-from">
        <AInput v-model="from" type="date" :label="t('dashboard.filters.from')" />
      </div>
      <div class="filters__date" data-test="dashboard-to">
        <AInput v-model="to" type="date" :label="t('dashboard.filters.to')" :error="problemText" />
      </div>
      <AButton type="submit" variant="secondary" data-test="dashboard-apply">
        {{ t('dashboard.filters.apply') }}
      </AButton>
    </form>
  </section>
</template>

<style scoped>
.filters {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.filters__top {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.filters__top > .filters__chips {
  flex: 1 1 auto;
  min-width: 0;
}

.filters__type {
  flex: 0 0 132px;
}

/* Two groups of chips; the types go under the periods only where both do not fit. */
@media (min-width: 900px) {
  .filters__top {
    flex-wrap: wrap;
    gap: var(--space-3) var(--space-4);
  }

  .filters__top > .filters__chips {
    flex: 0 1 auto;
  }
}

.filters__dates {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: var(--space-3);
}

.filters__date {
  flex: 1 1 150px;
  max-width: 220px;
}

.filters__dates > :last-child {
  margin-top: calc(var(--font-size-md) * 1.5 + var(--space-1));
}

@media (max-width: 480px) {
  .filters__dates > :last-child {
    margin-top: 0;
  }
}

/* One row that slides sideways when it does not fit. The edge fades out over the padding, so the
   last chip is clear of it once the row is at its end; the rest leaves room for focus rings. */
.filters__chips {
  --edge: var(--space-6);
  position: relative;
  display: flex;
  gap: var(--space-2);
  margin: calc(var(--space-1) * -1);
  padding: var(--space-1);
  padding-inline-end: var(--edge);
  overflow-x: auto;
  scrollbar-width: none;
  mask-image: linear-gradient(to left, transparent, #000 var(--edge));
}

.filters__chips > * {
  flex: none;
}
</style>
