<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AButton,
  AIconButton,
  AInput,
  AProgress,
  AStatusPill,
  ATimer,
  formatDuration,
} from '@/shared/ui'
import { MaxTimerMs, type Timer } from '@/shared/api/contract'
import { parseDuration } from '@/shared/lib/amount'
import { useCommand } from '../useCommand'
import { remainingMs, totalRunMs, useServerClock } from '../useServerClock'

/**
 * Board timer (design 1, M1-03). The server owns the timer; this only displays it against the
 * server clock (offset from `hello`) and sends timer commands. At 0 it shows "time's up" and
 * waits for the server's TimerEnded.
 */
const props = defineProps<{
  timer: Timer
  stepMs: number
  initialMs: number
  showTotalTime: boolean
  readonly: boolean
}>()

const { t } = useI18n()
const now = useServerClock(250)
const { run, busy } = useCommand()

const remaining = computed(() => remainingMs(props.timer, now.value))
const seconds = computed(() => Math.ceil(remaining.value / 1000))
const running = computed(() => props.timer.state === 'running')
/**
 * Time's up: running at 0, or stopped at 0 after having run — TimerEnded arrives within
 * milliseconds, so the stopped state must show it too (QA BUG-05). A reset restores the
 * initial time, so it is never taken for expiry.
 */
const timesUp = computed(
  () =>
    (running.value && remaining.value <= 0) ||
    (props.timer.state === 'stopped' && props.timer.remainingMs <= 0 && props.timer.runMs > 0),
)
const shown = computed(() => formatDuration(seconds.value))
const total = computed(() => formatDuration(Math.floor(totalRunMs(props.timer, now.value) / 1000)))
const progress = computed(() => {
  const max = Math.max(props.initialMs, remaining.value, 1)
  return Math.round((remaining.value / max) * 100)
})

const status = computed(() => {
  if (timesUp.value) return { pill: 'error' as const, text: t('timer.timesUp') }
  if (running.value) return { pill: 'active' as const, text: t('timer.running') }
  if (props.timer.state === 'paused')
    return { pill: 'reconnecting' as const, text: t('timer.paused') }
  return { pill: 'idle' as const, text: t('timer.stopped') }
})

const step = computed(() => formatDuration(props.stepMs / 1000))
const doubleStep = computed(() => formatDuration((props.stepMs * 2) / 1000))

// ── commands ──
function toggle() {
  if (props.readonly || busy.value) return
  void run(running.value ? 'timer.pause' : 'timer.start', {})
}

function reset() {
  if (props.readonly || busy.value) return
  void run('timer.reset', {})
}

function add(steps: number) {
  if (props.readonly || busy.value) return
  void run('timer.add', { deltaMs: props.stepMs * steps })
}

// ── typing a time ──
const editing = ref(false)
const draft = ref('')
const tried = ref(false)
const input = ref<InstanceType<typeof AInput>>()
const parsed = computed(() => parseDuration(draft.value))
const editError = computed(() =>
  tried.value && (parsed.value === undefined || parsed.value > MaxTimerMs)
    ? t('timer.editInvalid')
    : undefined,
)

async function startEdit() {
  if (props.readonly) return
  draft.value = shown.value
  tried.value = false
  editing.value = true
  await nextTick()
  input.value?.focus()
}

const digits = ref<InstanceType<typeof ATimer>>()

/** Leaves the time form and puts focus back on the digits that opened it. */
async function stopEdit() {
  editing.value = false
  await nextTick()
  ;(digits.value?.$el as HTMLElement | undefined)?.focus()
}

// The auction ended: the timer can no longer be set.
watch(
  () => props.readonly,
  (off) => {
    if (off) editing.value = false
  },
)

async function submitEdit() {
  tried.value = true
  if (editError.value || parsed.value === undefined) return
  if (await run('timer.set', { remainingMs: parsed.value })) await stopEdit()
}

defineExpose({ toggle, reset, add })
</script>

<template>
  <section class="timer" aria-labelledby="timer-title" data-test="timer-panel">
    <div class="timer__head">
      <h2 id="timer-title" class="timer__title">{{ t('timer.title') }}</h2>
      <AStatusPill :status="status.pill" size="md" data-test="timer-status">{{
        status.text
      }}</AStatusPill>
    </div>

    <form
      v-if="editing"
      class="timer__edit"
      novalidate
      data-test="timer-edit"
      @submit.prevent="submitEdit"
      @keydown.esc.stop="stopEdit"
    >
      <AInput
        ref="input"
        v-model="draft"
        :label="t('timer.editLabel')"
        :hint="t('timer.editHint')"
        :error="editError"
        numeric
        autocomplete="off"
      />
      <div class="timer__edit-actions">
        <AButton variant="ghost" size="sm" @click="stopEdit">{{ t('timer.cancel') }}</AButton>
        <AButton type="submit" size="sm" :loading="busy">{{ t('timer.set') }}</AButton>
      </div>
    </form>
    <div v-else class="timer__clock" :class="{ 'timer__clock--up': timesUp }">
      <ATimer
        ref="digits"
        :seconds="seconds"
        size="lg"
        :paused="timer.state !== 'running'"
        :urgent="running && seconds <= 10"
        :editable="!readonly"
        :label="readonly ? undefined : t('timer.label')"
        data-test="timer-digits"
        @edit="startEdit"
      />
    </div>

    <!-- Decorative: the digits carry the value; a live progressbar would chatter every tick. -->
    <div aria-hidden="true">
      <AProgress :value="progress" :label="t('timer.progress')" size="sm" />
    </div>

    <p v-if="showTotalTime" class="timer__total a-num" data-test="timer-total">
      {{ t('timer.total', { time: total }) }}
    </p>

    <template v-if="!readonly">
      <div class="timer__steps">
        <AButton
          variant="secondary"
          class="a-num"
          :soft-disabled="busy"
          :aria-label="t('timer.subtract', { time: step })"
          data-test="timer-minus"
          @click="add(-1)"
        >
          −{{ step }}
        </AButton>
        <AButton
          variant="secondary"
          class="a-num"
          :soft-disabled="busy"
          :aria-label="t('timer.add', { time: step })"
          data-test="timer-plus"
          @click="add(1)"
        >
          +{{ step }}
        </AButton>
        <AButton
          variant="secondary"
          class="a-num"
          :soft-disabled="busy"
          :aria-label="t('timer.addDouble', { time: doubleStep })"
          data-test="timer-plus2"
          @click="add(2)"
        >
          +{{ doubleStep }}
        </AButton>
      </div>
      <div class="timer__main">
        <AButton
          size="lg"
          block
          :icon-start="running ? 'pause' : 'play'"
          :loading="busy"
          data-test="timer-toggle"
          @click="toggle"
        >
          {{
            running
              ? t('timer.pause')
              : timer.state === 'paused'
                ? t('timer.resume')
                : t('timer.start')
          }}
        </AButton>
        <AIconButton
          icon="reset"
          size="xl"
          :label="t('timer.reset')"
          :soft-disabled="busy"
          data-test="timer-reset"
          @click="reset"
        />
      </div>
    </template>
  </section>
</template>

<style scoped>
.timer {
  /* The digits grow with the window: 64 px on a laptop, 104 px on a 1920 px screen. */
  --text-timer-size: clamp(64px, 5.4vw, 104px);
  display: flex;
  flex: none;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5) var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.timer__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
}

.timer__title {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
}

.timer__clock {
  display: flex;
  justify-content: center;
}

.timer__clock--up :deep(.a-timer) {
  color: var(--color-danger);
}

.timer__edit {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.timer__edit-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
}

.timer__total {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
  text-align: center;
}

.timer__steps {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--space-2);
}

.timer__main {
  display: flex;
  gap: var(--space-2);
}

.timer__main > :first-child {
  flex: 1 1 auto;
}
</style>
