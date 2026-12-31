<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABadge,
  AButton,
  AConsoleLogo,
  AIcon,
  APopover,
  ASpinner,
  breakpoints,
  type IconName,
} from '@/shared/ui'
import type { Bid, CheckItem, CheckVerdict } from '@/shared/api/contract'
import { linkHost, safeHref } from '@/shared/lib/links'
import { checkScore, otherTitles } from '../check'
import { useAuctionStore } from '../store'
import { useCapabilities } from '../useCapabilities'
import { useCommand } from '../useCommand'

/**
 * The AI check on a queued bid (M6-07, m6-design §8): the title it found with its links, the
 * score and the reasons, titles to pick from, or one quiet line when there is no result. Its own
 * actions change only what is shown here; the card's buttons place and refund, and keep working
 * while a check runs. Everything from the server is shown as text.
 */
const props = defineProps<{
  bid: Bid
  readonly: boolean
  /** The rules changed after this check (known for the streamer only). */
  olderRules?: boolean
}>()

const { t, te } = useI18n()
const store = useAuctionStore()
const caps = useCapabilities()
const { run, busy } = useCommand()
const uid = useId()

const check = computed(() => props.bid.check)
const state = computed(() => check.value?.state)
const item = computed(() => check.value?.item)
/** Without rules there is nothing to judge: the title and its links are the whole result. */
const linksOnly = computed(() => check.value?.route === 'links')

const canReview = computed(() => !props.readonly && caps.canCommand('ai.recheck'))
const canScore = computed(() => canReview.value && state.value === 'done' && !linksOnly.value)

/** Folded on a phone, where a card with every reason would fill the screen. */
const open = ref(window.matchMedia?.(`(min-width: ${breakpoints.lg}px)`)?.matches ?? true)

const titles = computed(() => {
  if (!check.value || state.value === 'checking') return []
  if (linksOnly.value && item.value) return []
  return otherTitles(check.value)
})

const links = computed(() =>
  (item.value?.links ?? []).flatMap((link) => {
    const href = safeHref(link.url)
    if (!href) return []
    const key = `aiCheck.stores.${link.kind}`
    return [{ href, name: te(key) ? t(key) : linkHost(href) }]
  }),
)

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

const otherType = computed(() => !!item.value && item.value.type !== store.meta?.type)

/** "game · 2024": the parts that are known. */
function facts(title: CheckItem): string {
  const key = `aiCheck.type.${title.type}`
  return [te(key) ? t(key) : '', title.year ? String(title.year) : ''].filter(Boolean).join(' · ')
}

function exclusiveLabel(title: CheckItem): string {
  const key = `lots.exclusive.${title.exclusive}`
  return te(key) ? t(key) : ''
}

function choose(title: CheckItem) {
  if (!busy.value) void run('ai.choose', { bidId: props.bid.id, itemId: title.id })
}

function setScore(value: number, close: () => void) {
  close()
  if (!busy.value) void run('ai.override', { bidId: props.bid.id, score: value })
}

function recheck() {
  void run('ai.recheck', { bidId: props.bid.id })
}
</script>

<template>
  <div
    v-if="check"
    class="bid-check"
    role="group"
    :aria-label="t('aiCheck.label')"
    :aria-busy="state === 'checking' || busy || undefined"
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
      <p v-if="state === 'unavailable'" class="bid-check__quiet" data-test="check-unavailable">
        {{ reasonText }}
      </p>

      <div v-if="item" class="bid-check__item" data-test="check-item">
        <p class="bid-check__title">
          <strong>{{ item.title }}</strong>
          <AConsoleLogo :console="item.exclusive" :label="exclusiveLabel(item)" :size="14" />
          <span class="bid-check__facts a-num">{{ facts(item) }}</span>
          <ABadge
            v-if="otherType"
            tone="warning"
            size="sm"
            :title="t('aiCheck.otherTypeHint')"
            data-test="check-other-type"
            >{{ t('aiCheck.otherType') }}</ABadge
          >
        </p>
        <p v-if="links.length" class="bid-check__links">
          <a
            v-for="link in links"
            :key="link.href"
            :href="link.href"
            class="bid-check__link"
            target="_blank"
            rel="noopener noreferrer nofollow"
            draggable="false"
            :aria-label="t('aiCheck.linkLabel', { title: item.title, store: link.name })"
            data-test="check-link"
            >{{ link.name }}</a
          >
        </p>
      </div>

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
        <ABadge
          v-if="olderRules"
          size="sm"
          :title="t('aiCheck.olderRulesHint')"
          data-test="check-older-rules"
          >{{ t('aiCheck.olderRules')
          }}<span class="a-visually-hidden">. {{ t('aiCheck.olderRulesHint') }}</span></ABadge
        >
        <button
          v-if="verdicts.length"
          type="button"
          class="bid-check__toggle"
          :aria-expanded="open"
          :aria-controls="`${uid}-reasons`"
          data-test="check-toggle"
          @click="open = !open"
        >
          {{ t('aiCheck.reasons') }}
          <AIcon
            name="chevron-down"
            :size="14"
            class="bid-check__chevron"
            :class="{ 'bid-check__chevron--open': open }"
          />
        </button>
      </div>

      <ul
        v-if="verdicts.length"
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
      </ul>

      <div v-if="titles.length" class="bid-check__titles" data-test="check-titles">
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
              :aria-disabled="canReview && busy ? 'true' : undefined"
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

      <div v-if="canReview" class="bid-check__actions">
        <APopover v-if="canScore" :label="t('aiCheck.setScoreTitle')" :width="264">
          <template #trigger="{ toggle, triggerProps }">
            <AButton
              variant="ghost"
              size="sm"
              icon-start="pencil"
              v-bind="triggerProps"
              :soft-disabled="busy"
              data-test="check-set-score"
              @click="toggle"
              >{{ t('aiCheck.setScore') }}</AButton
            >
          </template>
          <template #default="{ close }">
            <p class="bid-check__score-title">{{ t('aiCheck.setScoreTitle') }}</p>
            <div class="bid-check__scores">
              <button
                v-for="n in 10"
                :key="n"
                type="button"
                class="bid-check__score a-num"
                :aria-label="t('aiCheck.scoreLabel', { score: n })"
                :aria-pressed="n === score"
                :data-test="`check-score-${n}`"
                @click="setScore(n, close)"
              >
                {{ n }}
              </button>
            </div>
          </template>
        </APopover>
        <AButton
          variant="ghost"
          size="sm"
          icon-start="refresh"
          :soft-disabled="busy"
          data-test="check-again"
          @click="recheck"
          >{{ t('aiCheck.recheck') }}</AButton
        >
      </div>
    </template>
  </div>
</template>

<style scoped>
.bid-check {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
  padding: var(--space-2-5) var(--space-3);
  border-radius: var(--radius-control);
  background: var(--color-surface);
  font-size: var(--font-size-md);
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

.bid-check__item {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.bid-check__title {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-1-5);
}

.bid-check__title > strong {
  min-width: 0;
  font-size: var(--font-size-base);
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.bid-check__facts,
.bid-check__muted {
  color: var(--color-text-2);
}

.bid-check__links {
  display: flex;
  flex-wrap: wrap;
  gap: 0 var(--space-3);
}

.bid-check__link {
  display: inline-flex;
  align-items: center;
  min-height: var(--control-height-xs);
  overflow-wrap: anywhere;
}

.bid-check__result {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1-5) var(--space-2);
}

.bid-check__toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  min-height: var(--control-height-sm);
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

/* The ghost buttons' text lines up with the text above them. */
.bid-check__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
  margin-inline: calc(-1 * var(--space-3));
}

.bid-check__score-title {
  padding-bottom: var(--space-2);
  font-weight: var(--font-weight-medium);
}

.bid-check__scores {
  display: grid;
  grid-template-columns: repeat(5, 1fr);
  gap: var(--space-1);
}

.bid-check__score {
  height: var(--control-height-sm);
  padding: 0;
  border: var(--border-width) solid var(--color-border-strong);
  border-radius: var(--radius-sm);
  background: transparent;
  font-weight: var(--font-weight-medium);
}

.bid-check__score:hover {
  background: var(--color-surface-2);
}

.bid-check__score[aria-pressed='true'] {
  border-color: var(--color-accent);
  background: var(--color-accent);
  color: var(--color-on-accent);
}

@media (pointer: coarse) {
  .bid-check__link,
  .bid-check__toggle,
  .bid-check__pick--button,
  .bid-check__score {
    min-height: var(--touch-target-min);
  }

  .bid-check__link {
    min-width: var(--touch-target-min);
  }
}
</style>
