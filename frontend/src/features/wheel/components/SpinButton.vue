<script lang="ts">
import type { IconName } from '@/shared/ui'

/** What helps when the wheel cannot spin: the main button does that instead (WH-05). */
export interface WayOut {
  id: string
  label: string
  icon?: IconName
  busy?: boolean
  /** `data-test` of the button. */
  test: string
}
</script>

<script setup lang="ts">
import { computed, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'

/**
 * The main button of the wheel page: spin, or the way out of what blocks spinning. When there is
 * neither, it stays focusable (aria-disabled) and points at the page's reason with
 * aria-describedby, so keyboard and screen-reader users hear why.
 *
 * While the wheel turns, its place says for how long (WH-06, WH-14): in the toolbar the button
 * keeps the focus; in the phone's bar (`bar`) it is a line of text.
 */
const props = defineProps<{
  label: string
  /** Spinning is not possible now; the reason is the element `describedby` names. */
  blocked?: boolean
  describedby?: string
  /** The command is on its way. */
  busy?: boolean
  way?: WayOut
  /** The wheel turns, or has just stopped and its result is about to come. */
  phase?: 'turning' | 'stopped'
  /** Whole seconds until the result. A ref in an object: only this button follows it. */
  clock: { readonly secondsLeft: Readonly<Ref<number>> }
  bar?: boolean
}>()
const emit = defineEmits<{ spin: []; way: [id: string] }>()

const { t } = useI18n()
const fmt = useFormat()

const turning = computed(() => props.phase === 'turning')
/** In the toolbar the button keeps its last word until the result is there. */
const asText = computed(() => props.bar && !!props.phase)
const helps = computed(() => (props.phase ? undefined : props.way))
const status = computed(() =>
  turning.value
    ? t('wheelGame.bar.turning', { n: fmt.num(Math.max(1, props.clock.secondsLeft.value)) })
    : t('wheelGame.bar.stopped'),
)

function onClick() {
  if (helps.value) emit('way', helps.value.id)
  else if (!props.blocked && !props.busy && !props.phase) emit('spin')
}
</script>

<template>
  <p
    v-if="asText"
    class="spin-button spin-button--text spin-button--bar a-num"
    tabindex="-1"
    data-wheel-main
    data-test="wheel-turning"
  >
    <span :data-test="turning ? 'wheel-countdown' : undefined">{{ status }}</span>
  </p>
  <AButton
    v-else
    :icon-start="turning ? undefined : helps ? helps.icon : 'play'"
    class="spin-button"
    :class="{
      'spin-button--turning': turning,
      'spin-button--bar': bar,
      'spin-button--way': !!helps,
    }"
    :soft-disabled="turning || (!helps && (blocked || !!phase))"
    :loading="helps ? helps.busy : busy && !phase"
    :aria-busy="turning ? 'true' : undefined"
    :aria-describedby="describedby"
    data-wheel-main
    data-testid="truncation-check"
    :data-test="helps ? helps.test : 'wheel-spin'"
    @click="onClick"
  >
    <span v-if="turning" class="a-num" data-test="wheel-countdown">{{ status }}</span>
    <template v-else>{{ helps ? helps.label : label }}</template>
  </AButton>
</template>

<style scoped>
.spin-button {
  /* Room for every text it can have: nothing beside it moves when that changes. */
  min-width: 228px;
  height: 48px;
  padding-inline: var(--space-4);
  font-family: var(--font-display);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
}

.spin-button--bar {
  flex: 1 1 auto;
  min-width: 0;
  height: var(--control-height-lg);
  padding-inline: var(--space-2);
  font-size: var(--font-size-xl);
}

/* These words are longer than "Spin", and the reason above says what it is about. */
.spin-button--bar.spin-button--way {
  font-size: var(--font-size-lg);
}

@media (max-width: 359px) {
  .spin-button--bar.spin-button--way {
    font-size: var(--font-size-base);
  }

  .spin-button--bar.spin-button--way :deep(svg) {
    display: none;
  }
}

.spin-button--text,
.spin-button--turning {
  border: var(--border-width) solid var(--color-border);
  background: var(--color-surface);
  color: var(--color-text-2);
  font-family: var(--font-sans);
  font-size: var(--font-size-base);
  font-weight: var(--font-weight-medium);
}

.spin-button--text {
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-control);
  white-space: nowrap;
}

.spin-button--turning {
  cursor: progress;
}
</style>
