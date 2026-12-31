<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { ATimer } from '@/shared/ui'
import { useBoardTimer, type BoardTimerProps } from '../useBoardTimer'

/** The time in the phone's header, for a viewer who cannot control the timer (PG-02). */
const props = defineProps<BoardTimerProps>()
const { t } = useI18n()
const { seconds, running, timesUp, status } = useBoardTimer(props)
</script>

<template>
  <div class="phone-clock" role="group" :aria-label="t('timer.title')" data-test="phone-timer">
    <ATimer
      :seconds="seconds"
      size="sm"
      :paused="!running"
      :urgent="timesUp || (running && seconds <= 10)"
      class="phone-clock__time"
      data-test="phone-timer-digits"
    />
    <span class="phone-clock__state" data-test="phone-timer-status">{{ status.text }}</span>
  </div>
</template>

<style scoped>
.phone-clock {
  display: flex;
  flex: none;
  flex-direction: column;
  align-items: flex-end;
}

.phone-clock__time {
  font-size: var(--font-size-3xl);
}

.phone-clock__state {
  color: var(--color-text-2);
  font-size: var(--font-size-xs);
}
</style>
