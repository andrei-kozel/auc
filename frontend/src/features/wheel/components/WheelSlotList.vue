<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { percentOf, type WheelModel } from '../model'

/**
 * Who is on the wheel and their chance (design "3 · Wheel", Participants), largest first.
 * With *Hide amounts* the chances and bars are hidden: they reveal the standings (M1 §12).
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
      chance: percentOf(slot.weight, total),
      bar: top > 0 ? (slot.weight / top) * 100 : 0,
    }))
    .sort((a, b) => b.chance - a.chance || a.index - b.index)
})
</script>

<template>
  <section class="slots" aria-labelledby="wheel-slots-title">
    <header class="slots__head">
      <h2 id="wheel-slots-title" class="slots__title">{{ t('wheel.participants') }}</h2>
      <span class="slots__count a-num">{{ fmt.count('items', model.slots.length) }}</span>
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
        <span v-if="!hidden" class="slots__bar" aria-hidden="true">
          <span class="slots__fill" :style="{ width: `${row.bar}%` }" />
        </span>
        <span class="slots__chance a-num">{{
          hidden ? maskedAmount : `${fmt.pct(row.chance)}%`
        }}</span>
      </li>
    </ol>
  </section>
</template>

<style scoped>
.slots {
  display: flex;
  flex-direction: column;
  min-height: 0;
  padding: var(--space-4) var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.slots__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  margin-bottom: var(--space-2);
}

.slots__title {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-semibold);
}

.slots__count,
.slots__empty {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.slots__list {
  max-height: 420px;
  margin: 0;
  padding: 0;
  overflow-y: auto;
  list-style: none;
}

.slots__row {
  display: grid;
  grid-template-columns: 12px minmax(0, 1fr) 70px 64px;
  align-items: center;
  gap: var(--space-2-5);
  min-height: 34px;
  border-bottom: 1px solid var(--color-border);
  content-visibility: auto;
  contain-intrinsic-size: auto 34px;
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

.slots__bar {
  height: 6px;
  overflow: hidden;
  border-radius: var(--radius-pill);
  background: var(--color-surface-3);
}

.slots__fill {
  display: block;
  height: 100%;
  background: var(--color-accent);
}

.slots__chance {
  grid-column: 4;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-bold);
  text-align: right;
}
</style>
