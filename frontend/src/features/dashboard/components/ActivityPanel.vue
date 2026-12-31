<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DashboardActivity } from '@/shared/api/generated/dto'
import { useFormat } from '@/shared/i18n/format'
import { isoDay, parseDay, type DayRange } from '../range'
import { weekdayNames } from '../format'

/**
 * Bids per weekday (bars with numbers) and per day (a calendar: one column per week, Monday on
 * top). The calendar is a picture with a summary; the weekday list carries the numbers.
 */
const props = defineProps<{ activity: DashboardActivity; range: DayRange }>()
const { t, locale } = useI18n()
const fmt = useFormat()

const names = computed(() => weekdayNames(locale.value, 'long'))
const short = computed(() => weekdayNames(locale.value, 'short'))
const weekdayMax = computed(() => Math.max(1, ...props.activity.weekdays))
const total = computed(() => props.activity.weekdays.reduce((sum, n) => sum + n, 0))
const busiest = computed(() => {
  const counts = props.activity.weekdays
  const best = counts.indexOf(Math.max(...counts))
  return total.value > 0 && best >= 0 ? names.value[best] : undefined
})

const weekdays = computed(() =>
  props.activity.weekdays.map((n, i) => ({
    day: short.value[i] ?? '',
    text: t('dashboard.activity.weekday', { day: names.value[i] ?? '', n: fmt.num(n) }, n),
    width: (n / weekdayMax.value) * 100,
  })),
)

/** Levels 0–4 by share of the busiest day. */
function level(n: number, max: number): number {
  if (n <= 0) return 0
  return Math.min(4, Math.ceil((n / max) * 4))
}

const calendar = computed(() => {
  const from = parseDay(props.range.from)
  const to = parseDay(props.range.to)
  if (!from || !to) return []
  const counts = new Map(props.activity.days.map((d) => [d.date, d.bids]))
  const max = Math.max(1, ...props.activity.days.map((d) => d.bids))
  // Bids are grouped by created_at while auctions filter by ended_at: include any returned day
  // that falls just outside the selected auction-end range so it stays visible.
  let minDay = from
  let maxDay = to
  for (const d of props.activity.days) {
    if (d.bids <= 0) continue
    const parsed = parseDay(d.date)
    if (!parsed) continue
    if (parsed < minDay) minDay = parsed
    if (parsed > maxDay) maxDay = parsed
  }
  // Start on the Monday of the first week.
  const start = new Date(
    minDay.getFullYear(),
    minDay.getMonth(),
    minDay.getDate() - ((minDay.getDay() + 6) % 7),
  )
  const weeks: {
    key: string
    cells: { key: string; level: number; title: string; out: boolean }[]
  }[] = []
  for (let week = new Date(start); week <= maxDay; week.setDate(week.getDate() + 7)) {
    const cells = Array.from({ length: 7 }, (_, i) => {
      const day = new Date(week.getFullYear(), week.getMonth(), week.getDate() + i)
      const key = isoDay(day)
      const n = counts.get(key) ?? 0
      return {
        key,
        level: level(n, max),
        title: t('dashboard.activity.cell', { date: fmt.date(day), n: fmt.num(n) }, n),
        out: (day < from || day > to) && n === 0,
      }
    })
    weeks.push({ key: isoDay(week), cells })
  }
  return weeks
})
</script>

<template>
  <section class="activity" data-test="dashboard-activity">
    <h2 class="activity__title">{{ t('dashboard.activity.title') }}</h2>
    <p v-if="total === 0" class="activity__muted">{{ t('dashboard.activity.none') }}</p>
    <template v-else>
      <p class="activity__muted" data-test="activity-busiest">
        {{ t('dashboard.activity.busiest', { day: busiest }) }}
      </p>
      <h3 class="activity__h3">{{ t('dashboard.activity.weekdays') }}</h3>
      <ul class="activity__weekdays">
        <li v-for="row in weekdays" :key="row.day" class="activity__weekday">
          <span class="a-visually-hidden">{{ row.text }}</span>
          <span class="activity__day" aria-hidden="true">{{ row.day }}</span>
          <span class="activity__track" aria-hidden="true">
            <span class="activity__fill" :style="{ width: `${row.width}%` }" />
          </span>
        </li>
      </ul>
      <h3 class="activity__h3">{{ t('dashboard.activity.days') }}</h3>
      <div class="activity__scroll">
        <div class="activity__calendar" role="img" :aria-label="t('dashboard.activity.days')">
          <div v-for="week in calendar" :key="week.key" class="activity__week">
            <span
              v-for="cell in week.cells"
              :key="cell.key"
              class="activity__cell"
              :class="[`activity__cell--${cell.level}`, { 'activity__cell--out': cell.out }]"
              :title="cell.out ? undefined : cell.title"
            />
          </div>
        </div>
      </div>
      <p class="activity__scale" aria-hidden="true">
        {{ t('dashboard.activity.less') }}
        <span v-for="n in 5" :key="n" class="activity__cell" :class="`activity__cell--${n - 1}`" />
        {{ t('dashboard.activity.more') }}
      </p>
    </template>
  </section>
</template>

<style scoped>
.activity {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.activity__title {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.activity__h3 {
  margin-top: var(--space-2);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
}

.activity__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.activity__weekdays {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin: 0;
  padding: 0;
  list-style: none;
}

.activity__weekday {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.activity__day {
  flex: 0 0 var(--space-12);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.activity__track {
  flex: 1 1 auto;
  height: var(--space-2);
  overflow: hidden;
  border-radius: var(--radius-pill);
  background: var(--color-surface-3);
}

.activity__fill {
  display: block;
  height: 100%;
  border-radius: var(--radius-pill);
  background: var(--color-accent);
}

.activity__scroll {
  position: relative;
  overflow-x: auto;
}

.activity__calendar {
  display: flex;
  gap: var(--space-0-5);
  width: max-content;
}

.activity__week {
  display: flex;
  flex-direction: column;
  gap: var(--space-0-5);
}

.activity__cell {
  display: inline-block;
  width: var(--space-3);
  height: var(--space-3);
  border-radius: calc(var(--space-0-5) * 1.5);
  background: var(--color-surface-3);
}

.activity__cell--1 {
  background: var(--color-accent-soft);
}

.activity__cell--2 {
  background: color-mix(in srgb, var(--color-accent) 55%, var(--color-accent-soft));
}

.activity__cell--3 {
  background: var(--color-accent-2);
}

.activity__cell--4 {
  background: var(--color-accent);
}

.activity__cell--out {
  visibility: hidden;
}

.activity__scale {
  display: flex;
  align-items: center;
  gap: var(--space-0-5);
  color: var(--color-text-3);
  font-size: var(--font-size-xs);
}
</style>
