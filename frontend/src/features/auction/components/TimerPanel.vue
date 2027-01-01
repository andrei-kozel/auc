<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AIconButton, AInput, AProgress, AStatusPill, ATimer } from '@/shared/ui'
import type { Timer } from '@/shared/api/contract'
import { useShortcuts } from '../shortcuts'
import { useBoardTimer } from '../useBoardTimer'

/** Board timer of the wide layout (design 1, M1-03). */
const props = defineProps<{
  timer: Timer
  stepMs: number
  initialMs: number
  showTotalTime: boolean
  readonly: boolean
}>()

const { t } = useI18n()
const { shortcutTitle, iconTitle } = useShortcuts()
const {
  seconds,
  running,
  timesUp,
  shown,
  total,
  progress,
  status,
  toggleText,
  step,
  doubleStep,
  busy,
  toggle,
  reset,
  add,
  typed,
  set,
} = useBoardTimer(props)

// ── typing a time ──
const editing = ref(false)
const draft = ref('')
const tried = ref(false)
const input = ref<InstanceType<typeof AInput>>()
const editError = computed(() =>
  tried.value && typed(draft.value) === undefined ? t('timer.editInvalid') : undefined,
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
  if (await set(draft.value)) await stopEdit()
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
          :title="shortcutTitle(t('timer.subtract', { time: step }), 'timerMinus')"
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
          :title="shortcutTitle(t('timer.add', { time: step }), 'timerPlus')"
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
          :title="shortcutTitle(t('timer.addDouble', { time: doubleStep }), 'timerDouble')"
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
          :title="shortcutTitle(toggleText, 'timerToggle')"
          data-test="timer-toggle"
          @click="toggle"
        >
          {{ toggleText }}
        </AButton>
        <AIconButton
          icon="reset"
          size="xl"
          :label="t('timer.reset')"
          :soft-disabled="busy"
          :title="iconTitle(t('timer.reset'), 'timerReset')"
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
  padding: var(--space-3) var(--space-4) var(--space-4);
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

/* A laptop's window: 57 px less, for the bids (DT-01). A finger keeps its full-size buttons. */
@media (max-height: 899px) {
  .timer {
    --text-timer-size: 60px;
    gap: var(--space-2);
  }

  .timer__main :deep(.a-button) {
    height: var(--control-height-md);
  }

  .timer__main :deep(.a-icon-button) {
    width: var(--control-height-md);
    height: var(--control-height-md);
  }
}

@media (max-height: 699px) {
  .timer {
    --text-timer-size: 46px;
  }
}

@media (max-height: 899px) and (pointer: fine) {
  .timer__steps :deep(.a-button) {
    height: 36px;
  }
}
</style>
