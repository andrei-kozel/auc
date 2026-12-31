<script setup lang="ts">
import { nextTick, onBeforeUpdate, onUpdated, ref, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AIcon } from '@/shared/ui'
import type { Seal } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import SpinButton, { type WayOut } from './SpinButton.vue'
import WheelResult, { type WheelWinner } from './WheelResult.vue'

/**
 * The bar at the bottom of the wheel page on a phone (WH-01, WH-02, WH-05, WH-06): one line of
 * text and one row of buttons, always in view above the menu. Its height is the same in every
 * state but one, so the wheel keeps its place: the result comes up inside it.
 */
const props = defineProps<{
  /** The line: why the wheel cannot spin (`warning`), or a word about the next or last spin. */
  text: string
  warning?: boolean
  /** `data-test` of the text. */
  test?: string
  reasonId: string
  /** Beside the text: the ticket of the next spin or of the one that is on. */
  seal?: Seal | null
  /** Name of the chosen format; none when it cannot be chosen (a game, a turning wheel). */
  format?: string
  formatLocked?: boolean
  /** Rounds play by themselves; undefined outside a running game. */
  auto?: boolean
  spinLabel: string
  blocked: boolean
  busy: boolean
  way?: WayOut
  phase?: 'turning' | 'stopped'
  clock: { readonly secondsLeft: Readonly<Ref<number>> }
  /** The result, while it is on show. */
  winner?: WheelWinner
  reason?: string
  checked?: Seal
}>()
const emit = defineEmits<{
  spin: []
  way: [id: string]
  format: []
  toggleAuto: []
  respin: []
  confirm: []
  closeResult: []
  details: []
  history: []
}>()

const { t } = useI18n()
const fmt = useFormat()

const root = ref<HTMLElement>()
const result = ref<InstanceType<typeof WheelResult>>()

/** To the winner, else to the main button (or to the text in its place). */
function focus() {
  if (result.value) result.value.focus()
  else root.value?.querySelector<HTMLElement>('[data-wheel-main]')?.focus({ preventScroll: true })
}
const hasFocus = () => !!root.value?.contains(document.activeElement)
defineExpose({ focus, hasFocus })

// The states replace each other's buttons: the focus stays in the bar.
let had = false
onBeforeUpdate(() => {
  had = hasFocus()
})
onUpdated(() => {
  if (!had) return
  had = false
  // A tick later: a dialog that closes with this change gives the focus back first.
  void nextTick(() => {
    if (!document.activeElement || document.activeElement === document.body) focus()
  })
})

function closeResult() {
  emit('closeResult')
  void nextTick(focus)
}
</script>

<template>
  <section
    ref="root"
    class="bar"
    :class="{ 'bar--result': winner }"
    :aria-label="t('wheel.controls')"
    data-test="wheel-bar"
  >
    <WheelResult
      v-if="winner"
      ref="result"
      :winner="winner"
      :reason="reason"
      :reason-id="reasonId"
      :way="way"
      :checked="checked"
      @respin="emit('respin')"
      @confirm="emit('confirm')"
      @close="closeResult"
      @details="emit('details')"
      @history="emit('history')"
      @way="emit('way', $event)"
    />
    <template v-else>
      <div class="bar__line" :class="{ 'bar__line--warning': warning }">
        <span v-if="warning" class="bar__dot" aria-hidden="true" />
        <AIcon v-else-if="seal !== undefined && !test" name="shield" :size="16" />
        <p :id="reason ? reasonId : undefined" class="bar__text a-num" :data-test="test">
          {{ text }}
        </p>
        <template v-if="seal && !warning">
          <span aria-hidden="true">·</span>
          <a
            :href="`/tickets/${seal.id}`"
            target="_blank"
            rel="noopener"
            class="bar__link a-num"
            :aria-label="t('wheelGame.seal.openTicket', { n: fmt.num(seal.n) })"
            data-test="seal-ticket"
            >{{ t('wheelGame.seal.ticket', { n: fmt.num(seal.n) }) }}</a
          >
        </template>
      </div>
      <AButtonRow>
        <AButton
          v-if="auto !== undefined"
          size="lg"
          variant="secondary"
          class="bar__second"
          :icon-start="auto ? 'pause' : undefined"
          :aria-label="
            auto
              ? undefined
              : `${t('wheelGame.bar.auto')}: ${t('wheelGame.autoPlay').toLowerCase()}`
          "
          data-test="game-auto"
          @click="emit('toggleAuto')"
        >
          {{ auto ? t('wheelGame.autoPause') : t('wheelGame.bar.auto') }}
        </AButton>
        <AButton
          v-else-if="format"
          size="lg"
          variant="secondary"
          class="bar__second"
          icon-end="chevron-down"
          :soft-disabled="formatLocked"
          :aria-label="`${t('wheelGame.format.label')}: ${format}`"
          aria-haspopup="dialog"
          data-test="wheel-format"
          @click="emit('format')"
        >
          {{ format }}
        </AButton>
        <SpinButton
          bar
          :label="spinLabel"
          :blocked="blocked"
          :describedby="reason ? reasonId : undefined"
          :busy="busy"
          :way="way"
          :phase="phase"
          :clock="clock"
          @spin="emit('spin')"
          @way="emit('way', $event)"
        />
      </AButtonRow>
    </template>
  </section>
</template>

<style scoped>
.bar {
  padding: var(--space-2) var(--wheel-gutter) var(--wheel-bar-end);
  background: var(--color-bg);
}

.bar--result {
  padding-top: var(--space-4);
  border-top: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-xl) var(--radius-xl) 0 0;
  background: var(--color-surface);
  box-shadow: var(--shadow-2);
}

/* Two lines of text always have their room: the wheel must not move when a reason comes. */
.bar__line {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-1-5);
  height: 36px;
  margin-bottom: var(--space-1-5);
  color: var(--color-text-2);
  font-size: var(--font-size-md);
  line-height: 18px;
}

.bar__line--warning {
  justify-content: flex-start;
  gap: var(--space-2);
  padding-inline: var(--space-1);
  color: var(--color-text);
}

.bar__dot {
  flex: none;
  width: var(--space-2);
  height: var(--space-2);
  border-radius: 50%;
  background: var(--color-warning);
}

.bar__text {
  display: -webkit-box;
  min-width: 0;
  overflow: hidden;
  overflow-wrap: anywhere;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  line-clamp: 2;
}

.bar__text::first-letter {
  text-transform: uppercase;
}

.bar__link {
  display: inline-flex;
  flex: none;
  align-items: center;
  height: var(--touch-target-min);
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

.bar__second {
  padding-inline: var(--space-3);
}
</style>
