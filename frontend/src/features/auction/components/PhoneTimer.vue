<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AIconButton, AMenu, ATimer, type MenuItem } from '@/shared/ui'
import type { Timer } from '@/shared/api/contract'
import { useBoardTimer } from '../useBoardTimer'
import PromptSheet from './PromptSheet.vue'

/**
 * The auction timer on a phone (M4-08, UX-05): one line that stays in view above the tabs. The
 * time left (tap to type one) and, with the Timer permission (`readonly` false), start or pause,
 * a step less or more, and the rest behind "⋯".
 */
const props = defineProps<{
  timer: Timer
  stepMs: number
  initialMs: number
  showTotalTime: boolean
  readonly: boolean
}>()

const { t } = useI18n()
const clock = useBoardTimer(props)
const { seconds, running, timesUp, shown, status, step, doubleStep, busy } = clock

const note = computed(() =>
  props.showTotalTime
    ? `${status.value.text} · ${t('timer.total', { time: clock.total.value })}`
    : status.value.text,
)
/** "−" is here too: the strip drops its button when the time needs the room. */
const menu = computed<MenuItem[]>(() => [
  { id: 'plus2', label: t('timer.add', { time: doubleStep.value }), icon: 'plus' },
  { id: 'minus', label: t('timer.subtract', { time: step.value }), icon: 'minus' },
  { id: 'set', label: t('timer.setTime'), icon: 'pencil', test: 'phone-timer-set' },
  { id: 'reset', label: t('timer.reset'), icon: 'reset', test: 'phone-timer-reset' },
])

function act(id: string) {
  if (id === 'plus2') clock.add(2)
  else if (id === 'minus') clock.add(-1)
  else if (id === 'reset') clock.reset()
  else edit()
}

const editing = ref(false)
const draft = ref('')
const error = computed(() =>
  clock.typed(draft.value) === undefined ? t('timer.editInvalid') : undefined,
)

function edit() {
  if (props.readonly) return
  draft.value = shown.value
  editing.value = true
}

async function save(text: string) {
  draft.value = text
  if (await clock.set(text)) editing.value = false
}

// The auction ended: the timer can no longer be set.
watch(
  () => props.readonly,
  (off) => {
    if (off) editing.value = false
  },
)

defineExpose({ toggle: clock.toggle, reset: clock.reset, add: clock.add })
</script>

<template>
  <section class="phone-timer" :aria-label="t('timer.title')" data-test="phone-timer">
    <div class="phone-timer__time" :class="{ 'phone-timer__time--up': timesUp }">
      <ATimer
        :seconds="seconds"
        size="sm"
        :paused="!running"
        :urgent="running && seconds <= 10"
        :editable="!readonly"
        :label="readonly ? undefined : t('timer.label')"
        data-test="phone-timer-digits"
        @edit="edit"
      />
      <p class="phone-timer__note a-num" :title="note" data-test="phone-timer-status">{{ note }}</p>
    </div>
    <div v-if="!readonly" class="phone-timer__controls">
      <AIconButton
        icon="minus"
        size="lg"
        class="phone-timer__minus"
        :label="t('timer.subtract', { time: step })"
        :soft-disabled="busy"
        data-test="phone-timer-minus"
        @click="clock.add(-1)"
      />
      <AIconButton
        icon="plus"
        size="lg"
        :label="t('timer.add', { time: step })"
        :soft-disabled="busy"
        data-test="phone-timer-plus"
        @click="clock.add(1)"
      />
      <AIconButton
        :icon="running ? 'pause' : 'play'"
        variant="primary"
        size="lg"
        :label="clock.toggleText.value"
        :soft-disabled="busy"
        data-test="phone-timer-toggle"
        @click="clock.toggle"
      />
      <AMenu
        :items="menu"
        :label="t('timer.more')"
        variant="ghost"
        :soft-disabled="busy"
        data-test="phone-timer-more"
        @select="act"
      />
    </div>
    <PromptSheet
      v-if="!readonly"
      v-model:open="editing"
      :title="t('timer.setTime')"
      :label="t('timer.editLabel')"
      :submit-label="t('timer.set')"
      :initial="draft"
      :error="error"
      :busy="busy"
      @submit="save"
    />
  </section>
</template>

<style scoped>
.phone-timer {
  container-type: inline-size;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  height: 100%;
  padding: 0 var(--space-3);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.phone-timer__time {
  position: relative;
  flex: 1 1 0;
  min-width: 0;
}

/* The whole block opens the time field, not just the digits. */
.phone-timer__time :deep(button.a-timer)::after {
  position: absolute;
  inset: 0;
  content: '';
}

.phone-timer__time--up :deep(.a-timer) {
  color: var(--color-danger);
}

.phone-timer__note {
  overflow: hidden;
  color: var(--color-text-2);
  font-size: var(--font-size-xs);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.phone-timer__controls {
  display: flex;
  flex: none;
  gap: var(--space-1);
}

/* 320 px: hours would not fit beside four buttons. */
@container (max-width: 305px) {
  .phone-timer__minus {
    display: none;
  }
}
</style>
