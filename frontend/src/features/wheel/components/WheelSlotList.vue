<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { percentOf, type WheelModel } from '../model'

/**
 * Who is on the wheel (design "3 · Wheel", "Lots in the wheel"), largest first: chance, a bar
 * relative to the leader and the points. With *Hide amounts* the chances, bars and points are
 * hidden, and the rows keep the wheel's own order instead: they reveal the standings (M1 §12,
 * M3 review H8).
 */
const props = defineProps<{
  model: WheelModel
  hidden?: boolean
  /** Slot index of the revealed winner, highlighted. */
  winner?: number
}>()

const { t } = useI18n()
const fmt = useFormat()

const rows = computed(() => {
  const { slots, total } = props.model
  const top = slots.reduce((max, slot) => Math.max(max, slot.weight), 0)
  return slots
    .map((slot, index) => ({
      index,
      name: slot.name || '—',
      colour: slot.colour,
      weight: slot.weight,
      chance: percentOf(slot.weight, total),
      bar: top > 0 ? (slot.weight / top) * 100 : 0,
    }))
    .sort((a, b) => (props.hidden ? 0 : b.chance - a.chance) || a.index - b.index)
})

const totalLabel = computed(() =>
  props.hidden
    ? fmt.count('items', props.model.slots.length)
    : t('wheel.points', { amount: fmt.num(props.model.total) }),
)
</script>

<template>
  <section class="slots" aria-labelledby="wheel-slots-title">
    <header class="slots__head">
      <h2 id="wheel-slots-title" class="slots__title">{{ t('wheel.participants') }}</h2>
      <span class="slots__total a-num" data-test="wheel-slots-total">{{ totalLabel }}</span>
    </header>
    <p v-if="rows.length === 0" class="slots__empty">{{ t('wheel.noParticipants') }}</p>
    <ol v-else class="slots__list" :aria-label="t('wheel.listCaption')" data-test="wheel-slots">
      <li
        v-for="row in rows"
        :key="row.index"
        class="slots__row"
        :class="{ 'slots__row--winner': row.index === winner }"
      >
        <span class="slots__swatch" :class="`slots__swatch--${row.colour}`" aria-hidden="true" />
        <span class="slots__name">{{ row.name }}</span>
        <span class="slots__chance a-num">{{
          hidden ? maskedAmount : `${fmt.pct(row.chance)}%`
        }}</span>
        <template v-if="!hidden">
          <span class="slots__bar" aria-hidden="true">
            <span class="slots__fill" :style="{ width: `${row.bar}%` }" />
          </span>
          <span class="slots__points a-num">{{
            t('wheel.points', { amount: fmt.num(row.weight) })
          }}</span>
        </template>
      </li>
    </ol>
  </section>
</template>

<style scoped>
.slots {
  display: flex;
  flex-direction: column;
  min-height: 0;
  padding: var(--space-4) var(--space-4) var(--space-3);
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.slots__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  margin-bottom: var(--space-1-5);
}

.slots__title {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-semibold);
}

.slots__total,
.slots__empty {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.slots__list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 640px;
  margin: 0;
  padding: 0;
  overflow-y: auto;
  list-style: none;
}

.slots__row {
  display: grid;
  grid-template-columns: 12px minmax(0, 1fr) auto;
  align-items: center;
  gap: var(--space-1) var(--space-2-5);
  padding: var(--space-2) var(--space-2-5);
  border-radius: var(--radius-control);
  transition: background-color var(--duration-base);
  content-visibility: auto;
  contain-intrinsic-size: auto 52px;
}

.slots__row--winner {
  background: var(--color-accent-soft);
}

.slots__swatch {
  width: 12px;
  height: 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
}

.slots__swatch--1 {
  background: var(--color-wheel-1);
}

.slots__swatch--2 {
  background: var(--color-wheel-2);
}

.slots__swatch--3 {
  background: var(--color-wheel-3);
}

.slots__swatch--4 {
  background: var(--color-wheel-4);
}

.slots__name {
  overflow: hidden;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.slots__chance {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-bold);
  text-align: right;
}

.slots__bar {
  grid-column: 2;
  height: 4px;
  overflow: hidden;
  border-radius: var(--radius-pill);
  background: var(--color-surface-3);
}

.slots__fill {
  display: block;
  height: 100%;
  background: var(--color-accent);
  transition: width 0.5s;
}

.slots__points {
  color: var(--color-text-2);
  font-size: var(--font-size-xs);
  text-align: right;
}

@media (prefers-reduced-motion: reduce) {
  .slots__row,
  .slots__fill {
    transition: none;
  }
}
</style>
