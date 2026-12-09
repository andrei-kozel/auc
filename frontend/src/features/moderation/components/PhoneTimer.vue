<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AIconButton, ATimer, formatDuration } from '@/shared/ui'
import type { Timer } from '@/shared/api/contract'
import { useCommand } from '@/features/auction/useCommand'
import { remainingMs, useServerClock } from '@/features/auction/useServerClock'

/**
 * The auction timer in the phone header (M4-08): the time left against the server clock and,
 * with the Timer permission (`readonly` false), start/pause, minus and plus one step, reset.
 */
const props = defineProps<{ timer: Timer; stepMs: number; readonly: boolean }>()

const { t } = useI18n()
const now = useServerClock(250)
const { run, busy } = useCommand()

const remaining = computed(() => remainingMs(props.timer, now.value))
const seconds = computed(() => Math.ceil(remaining.value / 1000))
const running = computed(() => props.timer.state === 'running')
const step = computed(() => formatDuration(props.stepMs / 1000))
const stateText = computed(() =>
  running.value
    ? t('timer.running')
    : props.timer.state === 'paused'
      ? t('timer.paused')
      : t('timer.stopped'),
)

function toggle() {
  if (props.readonly || busy.value) return
  void run(running.value ? 'timer.pause' : 'timer.start', {})
}

function add(steps: number) {
  if (props.readonly || busy.value) return
  void run('timer.add', { deltaMs: props.stepMs * steps })
}

function reset() {
  if (props.readonly || busy.value) return
  void run('timer.reset', {})
}
</script>

<template>
  <div class="phone-timer" data-test="phone-timer">
    <ATimer
      :seconds="seconds"
      size="md"
      :paused="!running"
      :urgent="running && seconds <= 10"
      :label="`${t('timer.title')}: ${formatDuration(seconds)}, ${stateText}`"
    />
    <div v-if="!readonly" class="phone-timer__controls">
      <AIconButton
        :icon="running ? 'pause' : 'play'"
        variant="primary"
        size="lg"
        :label="running ? t('timer.pause') : t('timer.start')"
        :soft-disabled="busy"
        data-test="phone-timer-toggle"
        @click="toggle"
      />
      <AIconButton
        icon="minus"
        size="lg"
        :label="t('timer.subtract', { time: step })"
        :soft-disabled="busy"
        data-test="phone-timer-minus"
        @click="add(-1)"
      />
      <AIconButton
        icon="plus"
        size="lg"
        :label="t('timer.add', { time: step })"
        :soft-disabled="busy"
        data-test="phone-timer-plus"
        @click="add(1)"
      />
      <AIconButton
        icon="reset"
        size="lg"
        variant="ghost"
        :label="t('timer.reset')"
        :soft-disabled="busy"
        data-test="phone-timer-reset"
        @click="reset"
      />
    </div>
  </div>
</template>

<style scoped>
.phone-timer {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2) var(--space-3);
}

.phone-timer__controls {
  display: flex;
  gap: var(--space-1-5);
}
</style>
