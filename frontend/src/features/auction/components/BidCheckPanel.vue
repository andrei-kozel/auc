<script setup lang="ts">
import { computed, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABadge, AConsoleLogo, AIcon, ASpinner, type IconName } from '@/shared/ui'
import type { Bid, CheckItem, CheckVerdict } from '@/shared/api/contract'
import { checkScore, otherTitles } from '../check'
import { isCheckOpen, setCheckOpen } from '../openChecks'
import { useCapabilities } from '../useCapabilities'
import { useCommand } from '../useCommand'

/**
 * The AI check on a queued bid (M6-07, m6-design §8) under the title it found (BidRequest): the
 * score and one reason, all reasons on a click (DT-08), titles to pick from, or one quiet line when
 * there is no result. The card's "⋯" sets a score and checks again. Everything from the server is shown as text.
 */
const props = defineProps<{
  bid: Bid
  readonly: boolean
  /** The rules changed after this check (known for the streamer only). */
  olderRules?: boolean
  /** The card is setting a score or asking for a new check. */
  busy?: boolean
  /** On a phone: part of the card, without a box of its own. */
  compact?: boolean
}>()

const { t, te } = useI18n()
const caps = useCapabilities()
const { run, busy: choosing } = useCommand()
const uid = useId()

const check = computed(() => props.bid.check)
const state = computed(() => check.value?.state)
const item = computed(() => check.value?.item)
/** Without rules there is nothing to judge: the title and its links are the whole result. */
const linksOnly = computed(() => check.value?.route === 'links')

const canReview = computed(() => !props.readonly && caps.canCommand('ai.recheck'))

/** Closed at first: with every reason in it a card is higher than the queue. */
const open = computed({
  get: () => isCheckOpen(props.bid.id),
  set: (on) => setCheckOpen(props.bid.id, on),
})

const titles = computed(() => {
  if (!check.value || state.value === 'checking') return []
  if (linksOnly.value && item.value) return []
  return otherTitles(check.value)
})

const score = computed(() => (check.value ? checkScore(check.value) : undefined))
const verdict = computed<{ tone: 'success' | 'warning' | 'danger' | 'info'; text: string } | null>(
  () => {
    if (state.value !== 'done' || linksOnly.value) return null
    if (check.value?.override) return { tone: 'info', text: t('aiCheck.byPerson') }
    switch (check.value?.route) {
      case 'add':
        return { tone: 'success', text: t('aiCheck.route.add') }
      case 'rejected':
        return { tone: 'danger', text: t('aiCheck.route.rejected') }
      default:
        return { tone: 'warning', text: t('aiCheck.route.review') }
    }
  },
)
const verdicts = computed(() =>
  state.value === 'done' && !linksOnly.value ? (check.value?.verdicts ?? []) : [],
)

/** The reason that decided most: what is not met first, and a "must have" before the rest. */
const weight: Record<CheckVerdict['result'], number> = { fail: 0, unknown: 1, partly: 2, pass: 3 }
const mainReason = computed(() =>
  props.compact
    ? undefined
    : [...verdicts.value].sort(
        (a, b) =>
          (weight[a.result] ?? 1) - (weight[b.result] ?? 1) || Number(b.hard) - Number(a.hard),
      )[0],
)
/** What a click unfolds. Titles to choose between when none was found are never folded. */
const foldable = computed(() => verdicts.value.length > 0 || !!(verdict.value && props.olderRules))
const titlesFold = computed(
  () => !props.compact && foldable.value && !!item.value && titles.value.length > 0,
)

const signs: Record<CheckVerdict['result'], IconName> = {
  pass: 'check',
  partly: 'minus',
  fail: 'x',
  unknown: 'help',
}

const reasonText = computed(() => {
  const key = `aiCheck.unavailable.${check.value?.reason}`
  return te(key) ? t(key) : t('aiCheck.unavailable.other')
})

/** "game · 2024": the parts that are known. */
function facts(title: CheckItem): string {
  const key = `aiCheck.type.${title.type}`
  return [te(key) ? t(key) : '', title.year ? String(title.year) : ''].filter(Boolean).join(' · ')
}

/** A reason on one line, as the full list says it. */
const reasonLine = (rule: CheckVerdict) =>
  [
    rule.value ? `${rule.text}: ${rule.value}` : rule.text,
    rule.estimate ? t('aiCheck.estimate') : '',
  ]
    .filter(Boolean)
    .join(' ')

function exclusiveLabel(title: CheckItem): string {
  const key = `lots.exclusive.${title.exclusive}`
  return te(key) ? t(key) : ''
}

function choose(title: CheckItem) {
  if (!choosing.value && !props.busy)
    void run('ai.choose', { bidId: props.bid.id, itemId: title.id })
}
</script>

<template>
  <div
    v-if="check"
    class="bid-check"
    :class="{ 'bid-check--compact': compact }"
    role="group"
    :aria-label="t('aiCheck.label')"
    :aria-busy="state === 'checking' || choosing || busy || undefined"
    :data-state="state"
    data-test="bid-check"
  >
    <p v-if="state === 'checking'" class="bid-check__quiet" data-test="check-running">
      <ASpinner :size="14" />
      <span>{{
        item ? t('aiCheck.checkingTitle', { title: item.title }) : t('aiCheck.checking')
      }}</span>
    </p>

    <template v-else>
      <p
        v-if="state === 'unavailable' && !check.guess"
        class="bid-check__quiet"
        data-test="check-unavailable"
      >
        {{ reasonText }}
      </p>

      <div v-if="verdict" class="bid-check__result">
        <ABadge
          :tone="verdict.tone"
          :icon="check.override ? 'user' : 'sparkle'"
          numeric
          data-test="check-score"
        >
          <span v-if="score">
            <span aria-hidden="true">{{ t('aiCheck.score', { score }) }}</span>
            <span class="a-visually-hidden">{{ t('aiCheck.scoreLabel', { score }) }}</span> ·
            {{ verdict.text }}
          </span>
          <template v-else>{{ verdict.text }}</template>
        </ABadge>
        <button
          v-if="foldable"
          type="button"
          class="bid-check__toggle"
          :aria-expanded="open"
          :aria-controls="`${uid}-reasons`"
          data-test="check-toggle"
          @click="open = !open"
        >
          {{ titlesFold ? t('aiCheck.details') : t('aiCheck.reasons') }}
          <AIcon
            name="chevron-down"
            :size="14"
            class="bid-check__chevron"
            :class="{ 'bid-check__chevron--open': open }"
          />
        </button>
      </div>

      <p
        v-if="!open && (mainReason || (olderRules && verdict && !compact))"
        class="bid-check__short"
        data-test="check-short"
      >
        <span v-if="olderRules" class="bid-check__old">{{ t('aiCheck.olderRules') }}</span>
        <template v-if="mainReason">
          <AIcon
            :name="signs[mainReason.result] ?? 'help'"
            :size="14"
            class="bid-check__short-sign"
            :class="`bid-check__sign--${mainReason.result}`"
            :label="t(`aiCheck.result.${mainReason.result}`)"
          />
          <span class="bid-check__short-text" :title="reasonLine(mainReason)">{{
            reasonLine(mainReason)
          }}</span>
        </template>
      </p>

      <ul
        v-if="foldable"
        v-show="open"
        :id="`${uid}-reasons`"
        class="bid-check__reasons"
        data-test="check-reasons"
      >
        <li v-for="rule in verdicts" :key="rule.ruleId" class="bid-check__reason">
          <span
            class="bid-check__sign"
            :class="`bid-check__sign--${rule.result}`"
            :title="t(`aiCheck.result.${rule.result}`)"
          >
            <AIcon
              :name="signs[rule.result] ?? 'help'"
              :size="14"
              :label="t(`aiCheck.result.${rule.result}`)"
            />
          </span>
          <span class="bid-check__rule">
            {{ rule.text
            }}<span v-if="rule.hard" class="bid-check__muted"> ({{ t('aiCheck.mustHave') }})</span
            ><template v-if="rule.value">: {{ rule.value }}</template
            ><span v-if="rule.estimate" class="bid-check__muted">
              {{ ` ${t('aiCheck.estimate')}` }}</span
            >
          </span>
        </li>
        <li v-if="olderRules" class="bid-check__muted" data-test="check-older-rules">
          {{ t('aiCheck.olderRulesHint') }}
        </li>
      </ul>

      <div
        v-if="titles.length"
        v-show="open || !titlesFold"
        class="bid-check__titles"
        data-test="check-titles"
      >
        <p :id="`${uid}-titles`" class="bid-check__muted">
          {{ item ? t('aiCheck.pickOther') : t('aiCheck.pick') }}
        </p>
        <ul :aria-labelledby="`${uid}-titles`" class="bid-check__list">
          <li v-for="title in titles" :key="title.id">
            <component
              :is="canReview ? 'button' : 'span'"
              :type="canReview ? 'button' : undefined"
              class="bid-check__pick"
              :class="{ 'bid-check__pick--button': canReview }"
              :aria-disabled="canReview && (choosing || busy) ? 'true' : undefined"
              data-test="check-title"
              v-on="canReview ? { click: () => choose(title) } : {}"
            >
              <span class="bid-check__pick-title">{{ title.title }}</span>
              <AConsoleLogo :console="title.exclusive" :label="exclusiveLabel(title)" :size="14" />
              <span class="bid-check__facts a-num">{{ facts(title) }}</span>
            </component>
          </li>
        </ul>
      </div>
    </template>
  </div>
</template>

<style scoped>
.bid-check {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  font-size: var(--font-size-md);
}

.bid-check--compact {
  gap: var(--space-1-5);
}

.bid-check__quiet {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--color-text-2);
  overflow-wrap: anywhere;
}

.bid-check__quiet > span {
  min-width: 0;
}

.bid-check__facts,
.bid-check__muted {
  color: var(--color-text-2);
}

.bid-check__result {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1-5) var(--space-2);
}

/* One line: the whole reason is in its title and under the toggle. */
.bid-check__short {
  display: flex;
  align-items: center;
  gap: var(--space-1-5);
  min-width: 0;
  color: var(--color-text-2);
}

.bid-check__short-sign {
  flex: none;
}

.bid-check__short-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.bid-check__old {
  flex: none;
  color: var(--color-warning);
}

.bid-check__toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  min-height: var(--control-height-xs);
  margin-inline-start: auto;
  padding: 0 var(--space-1);
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

.bid-check__toggle:hover {
  color: var(--color-text);
}

.bid-check__chevron {
  transition: transform var(--duration-fast) var(--ease-standard);
}

.bid-check__chevron--open {
  transform: rotate(180deg);
}

.bid-check__reasons,
.bid-check__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1-5);
  margin: 0;
  padding: 0;
  list-style: none;
}

.bid-check__reason {
  display: flex;
  gap: var(--space-2);
}

.bid-check__sign {
  display: inline-flex;
  flex: none;
  align-items: center;
  height: calc(var(--font-size-md) * var(--line-height-body));
  color: var(--color-text-2);
}

.bid-check__sign--pass {
  color: var(--color-success);
}

.bid-check__sign--partly {
  color: var(--color-warning);
}

.bid-check__sign--fail {
  color: var(--color-danger);
}

.bid-check__rule {
  min-width: 0;
  overflow-wrap: anywhere;
}

.bid-check__titles {
  display: flex;
  flex-direction: column;
  gap: var(--space-1-5);
}

.bid-check__pick {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0 var(--space-1-5);
  width: 100%;
  text-align: start;
}

.bid-check__pick--button {
  min-height: var(--control-height-sm);
  padding: var(--space-1) var(--space-2-5);
  border: var(--border-width) solid var(--color-border-strong);
  border-radius: var(--radius-sm);
  background: transparent;
}

.bid-check__pick--button:hover {
  background: var(--color-surface-2);
}

.bid-check__pick--button[aria-disabled] {
  border-style: dashed;
  cursor: not-allowed;
}

.bid-check__pick-title {
  min-width: 0;
  overflow-wrap: anywhere;
}

@media (pointer: coarse) {
  .bid-check__toggle,
  .bid-check__pick--button {
    min-height: var(--touch-target-min);
  }
}
</style>
