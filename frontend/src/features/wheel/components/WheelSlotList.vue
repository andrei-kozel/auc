<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AIconButton } from '@/shared/ui'
import type { WheelGame } from '@/shared/api/contract'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { gameRows, isOver } from '../game'
import { percentOf, type WheelModel } from '../model'

/**
 * Who is on the wheel (design "3 · Wheel", "Lots in the wheel"), largest first: chance, a bar
 * relative to the leader and the points. With *Hide amounts* the chances, bars and points are
 * hidden, and the rows keep the wheel's own order instead: they reveal the standings (M1 §12,
 * M3 review H8).
 *
 * In a game (M7) it lists the game's lots instead of the slices, which are not the chances: the
 * chance to win, points won in a battle, and those that left, crossed out or hidden.
 */
const props = defineProps<{
  model: WheelModel
  hidden?: boolean
  /** Slot index of the revealed winner, highlighted. */
  winner?: number
  /** The game as it may be shown now. */
  game?: WheelGame | null
  /** A game lot's current name. */
  nameOf?: (key: string) => string
  /** Lots that left the game are not listed. */
  hideOut?: boolean
  /** Lots can be taken off the wheel (auction): `locked` while a game is on. */
  takeOff?: 'on' | 'locked'
}>()
const emit = defineEmits<{ takeOff: [lotId: string] }>()

const { t } = useI18n()
const fmt = useFormat()

interface Row {
  id: string | number
  key: string
  name: string
  /** 0: not on the wheel now. */
  colour: number
  weight: number
  chance: number
  bar: number
  won: number
  out: boolean
  winner: boolean
}

const rows = computed<Row[]>(() => (props.game ? rowsOfGame(props.game) : rowsOfWheel()))

function rowsOfWheel(): Row[] {
  const { slots, total } = props.model
  const top = slots.reduce((max, slot) => Math.max(max, slot.weight), 0)
  return slots
    .map((slot, index) => ({
      id: index,
      key: slot.key,
      name: slot.name || '—',
      colour: slot.colour,
      weight: slot.weight,
      chance: percentOf(slot.weight, total),
      bar: top > 0 ? (slot.weight / top) * 100 : 0,
      won: 0,
      out: false,
      winner: index === props.winner,
    }))
    .sort((a, b) => (props.hidden ? 0 : b.chance - a.chance) || a.id - b.id)
}

function rowsOfGame(game: WheelGame): Row[] {
  const colours = new Map(props.model.slots.map((slot) => [slot.key, slot.colour]))
  const list = gameRows(game, !!props.hidden).filter((row) => !row.out || !props.hideOut)
  const top = list.reduce((max, row) => (row.out ? max : Math.max(max, row.points)), 0)
  return list.map((row) => ({
    id: row.key,
    key: row.key,
    name: props.nameOf?.(row.key) || '—',
    colour: row.out ? 0 : (colours.get(row.key) ?? 0),
    weight: row.points,
    chance: row.chance,
    bar: top > 0 && !row.out ? (row.points / top) * 100 : 0,
    won: row.won,
    out: row.out,
    winner: !row.out && isOver(game),
  }))
}

const totalLabel = computed(() =>
  props.hidden
    ? fmt.count('items', props.game?.left.length ?? props.model.slots.length)
    : t('wheel.points', { amount: fmt.num(props.game?.total ?? props.model.total) }),
)
</script>

<template>
  <section class="slots" aria-labelledby="wheel-slots-title">
    <header class="slots__head">
      <h2 id="wheel-slots-title" class="slots__title" tabindex="-1">
        {{ t('wheel.participants') }}
      </h2>
      <span class="slots__total a-num" data-test="wheel-slots-total">{{ totalLabel }}</span>
    </header>
    <p v-if="game && !hidden" class="slots__caption" data-test="wheel-slots-caption">
      {{
        game.format === 'battle'
          ? t('wheelGame.chanceNoteBattle')
          : t('wheelGame.chanceNoteDropout')
      }}
    </p>
    <p v-if="rows.length === 0" class="slots__empty">{{ t('wheel.noParticipants') }}</p>
    <ol v-else class="slots__list" :aria-label="t('wheel.listCaption')" data-test="wheel-slots">
      <li
        v-for="row in rows"
        :key="row.id"
        class="slots__row"
        :class="{
          'slots__row--winner': row.winner,
          'slots__row--out': row.out,
          'slots__row--action': takeOff,
        }"
      >
        <span
          class="slots__swatch"
          :class="row.colour ? `slots__swatch--${row.colour}` : undefined"
          aria-hidden="true"
        />
        <component :is="row.out ? 's' : 'span'" class="slots__name">{{ row.name }}</component>
        <span v-if="row.out" class="slots__chance slots__chance--out">{{
          t('wheelGame.out')
        }}</span>
        <span v-else class="slots__chance a-num">{{
          hidden ? maskedAmount : `${fmt.pct(row.chance)}%`
        }}</span>
        <AIconButton
          v-if="takeOff && !row.out"
          icon="minus"
          size="sm"
          variant="ghost"
          class="slots__off"
          :label="t('wheelGame.takeOffLot', { name: row.name })"
          :disabled="takeOff === 'locked'"
          data-test="wheel-take-off"
          :data-wheel-lot="row.key"
          @click="emit('takeOff', row.key)"
        />
        <template v-if="!hidden && !row.out">
          <span class="slots__bar" aria-hidden="true">
            <span class="slots__fill" :style="{ transform: `translateX(${row.bar - 100}%)` }" />
          </span>
          <span class="slots__points a-num">
            {{ t('wheel.points', { amount: fmt.num(row.weight) }) }}
            <span v-if="row.won > 0" class="slots__won" data-test="wheel-points-won">{{
              t('wheelGame.pointsWon', { amount: fmt.num(row.won) })
            }}</span>
          </span>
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
  font-weight: var(--font-weight-medium);
}

.slots__title:focus {
  outline: none;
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
  max-height: var(--wheel-list-height, 640px);
  margin: 0;
  padding: 0;
  position: relative;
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

.slots__row--action {
  grid-template-columns: 12px minmax(0, 1fr) auto auto;
}

.slots__off {
  grid-row: 1 / span 2;
  grid-column: 4;
}

/*
 * Beside the wheel, with a mouse: the minus comes in the place of the colour, on hover and with the
 * keyboard, so the names have its room (DT-17) and nothing moves. Without hover it is always there.
 */
@media (min-width: 900px) and (hover: hover) {
  .slots__row--action {
    grid-template-columns: 12px minmax(0, 1fr) auto;
  }

  .slots__row--action .slots__off {
    grid-column: 1;
    justify-self: center;
    margin-inline: calc(-1 * var(--space-2-5));
    opacity: 0;
  }

  .slots__row--action .slots__swatch {
    grid-row: 1;
    grid-column: 1;
  }

  .slots__row--action:is(:hover, :has(:focus-visible)) {
    background: var(--color-surface-2);
  }

  .slots__row--action:is(:hover, :has(:focus-visible)) .slots__off {
    opacity: 1;
  }

  .slots__row--action:is(:hover, :has(:focus-visible)):has(.slots__off) .slots__swatch {
    visibility: hidden;
  }
}

.slots__caption {
  margin-bottom: var(--space-1-5);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.slots__row--out .slots__name,
.slots__chance--out {
  color: var(--color-text-2);
  font-weight: var(--font-weight-regular);
}

.slots__won {
  display: block;
  color: var(--color-success);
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
  font-weight: var(--font-weight-medium);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.slots__chance {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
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
  transition: transform 0.5s;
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
