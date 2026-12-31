<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABadge,
  ABanner,
  AButton,
  AButtonRow,
  AIconButton,
  AInput,
  ASkeleton,
  ASwitch,
  useToast,
} from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeConflict } from '@/shared/api/generated/dto'
import {
  MaxRewardPrefixLength,
  MaxRewardPromptLength,
  MaxRewardTitleLength,
  MaxRewards,
  type TwitchReward,
} from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { commandErrorMessage } from '@/features/auction/commandErrors'
import { useIntegrationsStore } from '../store'
import { twitchErrorText } from '../status'
import {
  activeRewards,
  defaultRewardColor,
  draftFrom,
  draftShape,
  isColor,
  newRow,
  nextCost,
  parseCost,
  retiringRewards,
  runeLength,
  titleOf,
  toWrite,
  validateDraft,
  type Problem,
  type RewardDraft,
} from '../rewards'

/**
 * Settings → Twitch rewards (M3-02, m3-design §5.4): prefix + cost per reward, a colour per
 * reward (or one for all), message required + prompt, bound to the timer. Save is synchronous
 * on the server, so every row comes back with its state and error.
 */
const emit = defineEmits<{ dirty: [edited: boolean] }>()
const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const store = useIntegrationsStore()
const uid = useId()

const draft = ref<RewardDraft | null>(null)
/** The version the draft was edited from (sent with the PUT). */
const baseVersion = ref(0)
/** The server rows the draft was started from, for "is anything changed". */
const baseShape = shallowRef<string>('')
const tried = ref(false)
const saving = ref(false)
const colorAll = ref(defaultRewardColor)

/** The reward set the draft was last reset from (a save resets at once; the watch skips it). */
let resetFrom: unknown = null

function reset() {
  const rewards = store.rewards
  resetFrom = rewards
  if (!rewards) {
    draft.value = null
    return
  }
  draft.value = draftFrom(rewards)
  baseVersion.value = rewards.version
  baseShape.value = JSON.stringify(draftShape(draft.value))
  tried.value = false
  colorAll.value = draft.value.rows[0]?.color ?? defaultRewardColor
}

const dirty = computed(
  () => draft.value !== null && JSON.stringify(draftShape(draft.value)) !== baseShape.value,
)

// The settings list on a phone names the section with unsaved rewards.
watch(dirty, (edited) => emit('dirty', edited))

// Follow the server (another tab saved, a Twitch-side edit was adopted) unless the user is editing.
watch(
  () => store.rewards,
  (rewards) => {
    if (!rewards) {
      draft.value = null
      return
    }
    // Already shown: a save stored its answer and reset to it (review nit: not twice).
    if (rewards === resetFrom) return
    if (!draft.value || !dirty.value) reset()
  },
  { immediate: true },
)

let release: (() => void) | undefined
onMounted(() => {
  release = store.watchRewards()
  void store.loadRewards().catch(() => {})
})
onBeforeUnmount(() => release?.())

const problems = computed(() => (draft.value ? validateDraft(draft.value) : null))
const show = (problem: Problem | undefined) =>
  tried.value && problem ? t(problem.key, problem.params ?? {}) : undefined

/** Characters as the server counts them (a native maxlength counts UTF-16 units; review N1). */
const promptCount = computed(() =>
  t('twitchRewards.titleCount', {
    used: runeLength(draft.value?.prompt.trim() ?? ''),
    max: MaxRewardPromptLength,
  }),
)

/** A too-long title shows at once (as the counter does), not only after Save. */
function titleError(key: number): string | undefined {
  const problem = problems.value?.rows[key]?.title
  return problem ? t(problem.key, problem.params ?? {}) : undefined
}

/** What the server says about the reward with this cost (from the last load or save). */
const serverRows = computed(() => {
  const map = new Map<number, TwitchReward>()
  for (const reward of activeRewards(store.rewards)) map.set(reward.cost, reward)
  return map
})
const retiring = computed(() => retiringRewards(store.rewards))

function serverRow(cost: string): TwitchReward | undefined {
  const value = parseCost(cost)
  return value === null ? undefined : serverRows.value.get(value)
}

type BadgeTone = 'success' | 'warning' | 'danger' | 'neutral'
function stateOf(cost: string): { text: string; tone: BadgeTone; error?: string } {
  const row = serverRow(cost)
  if (!row) return { text: t('twitchRewards.state.new'), tone: 'neutral' }
  switch (row.state) {
    case 'ok':
      return { text: t('twitchRewards.state.ok'), tone: 'success' }
    case 'pending':
      return { text: t('twitchRewards.state.pending'), tone: 'warning' }
    case 'missing':
      return {
        text: t('twitchRewards.state.missing'),
        tone: 'danger',
        error: twitchErrorText(row.errorCode || 'deleted_on_twitch', t),
      }
    default:
      return {
        text: t('twitchRewards.state.error'),
        tone: 'danger',
        error: twitchErrorText(row.errorCode, t),
      }
  }
}

function titleText(cost: string): string {
  const value = parseCost(cost)
  return titleOf(draft.value?.prefix ?? '', value ?? cost.trim())
}

/**
 * The title the reward has on Twitch now, when it differs from what Save would set: the streamer
 * renamed it on Twitch and the server adopted it (QA-11). Only while the prefix is the saved one.
 */
function renamedOnTwitch(cost: string): string | undefined {
  const row = serverRow(cost)
  if (!row || !draft.value || draft.value.prefix !== store.rewards?.prefix) return undefined
  return row.title && row.title !== titleText(cost) ? row.title : undefined
}

function titleCount(cost: string): string {
  return t('twitchRewards.titleCount', {
    used: runeLength(titleText(cost)),
    max: MaxRewardTitleLength,
  })
}

function addRow() {
  if (!draft.value || draft.value.rows.length >= MaxRewards) return
  draft.value.rows.push(newRow(String(nextCost(draft.value.rows)), colorAll.value))
}

function removeRow(key: number) {
  if (!draft.value || draft.value.rows.length <= 1) return
  draft.value.rows = draft.value.rows.filter((r) => r.key !== key)
}

function applyColorToAll() {
  if (!draft.value || !isColor(colorAll.value)) return
  for (const row of draft.value.rows) row.color = colorAll.value.toUpperCase()
}

async function save() {
  if (!draft.value || saving.value) return
  tried.value = true
  if (!problems.value?.ok) {
    toast.show({ message: t('twitchRewards.fixErrors'), tone: 'danger' })
    return
  }
  saving.value = true
  try {
    const result = await store.saveRewards(toWrite(baseVersion.value, draft.value))
    reset()
    const failed = activeRewards(result).some((r) => r.state === 'error' || r.state === 'missing')
    toast.show(
      failed
        ? { message: t('twitchRewards.savedWithErrors'), tone: 'danger' }
        : { message: t('twitchRewards.saved'), tone: 'success' },
    )
  } catch (error) {
    if (isApiError(error, CodeConflict)) {
      // Another tab (or Twitch) changed the set first: show the latest, the edits are dropped.
      // If the latest can't be loaded, keep the edits (resetting would show the old set as
      // "the latest"); the next Save conflicts again and retries the load (review L27).
      const loaded = await store.loadRewards().then(
        () => true,
        () => false,
      )
      if (!loaded) {
        toast.show({ message: t('twitchRewards.conflictLoadFailed'), tone: 'danger' })
        return
      }
      reset()
      toast.show({ message: t('twitchRewards.conflict'), tone: 'danger', duration: 10000 })
      return
    }
    toast.show({ message: commandErrorMessage(error, t, undefined, fmt.num), tone: 'danger' })
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <section class="rewards" :aria-labelledby="`${uid}-title`" data-test="rewards-editor">
    <div>
      <h3 :id="`${uid}-title`" class="rewards__title">{{ t('twitchRewards.title') }}</h3>
      <p class="rewards__lead">{{ t('twitchRewards.lead') }}</p>
    </div>

    <div
      v-if="store.rewardsStatus === 'loading' || store.rewardsStatus === 'idle'"
      aria-busy="true"
      :aria-label="t('twitchRewards.loading')"
      class="rewards__loading"
    >
      <ASkeleton v-for="n in 3" :key="n" shape="block" height="44px" />
    </div>

    <ABanner v-else-if="store.rewardsStatus === 'error' && !draft" tone="danger" compact>
      {{ t('twitchRewards.loadFailed') }}
      <template #actions>
        <AButton variant="secondary" size="sm" @click="store.loadRewards().catch(() => {})">
          {{ t('common.retry') }}
        </AButton>
      </template>
    </ABanner>

    <form v-else-if="draft" class="rewards__form" novalidate @submit.prevent="save">
      <AInput
        v-model="draft.prefix"
        :label="t('twitchRewards.prefix')"
        :hint="t('twitchRewards.prefixHint', { max: MaxRewardPrefixLength })"
        :error="show(problems?.prefix)"
        data-test="rewards-prefix"
      />

      <div class="rewards__color-all">
        <label class="rewards__color" :for="`${uid}-all`">
          <span class="rewards__color-label">{{ t('twitchRewards.colorAll') }}</span>
          <input
            :id="`${uid}-all`"
            v-model="colorAll"
            type="color"
            class="rewards__swatch"
            data-test="rewards-color-all"
          />
        </label>
        <AButton
          variant="secondary"
          size="sm"
          data-test="rewards-apply-color"
          @click="applyColorToAll"
        >
          {{ t('twitchRewards.applyColor') }}
        </AButton>
      </div>

      <ul class="rewards__rows" :aria-label="t('twitchRewards.rewardsLabel')">
        <li
          v-for="(row, index) in draft.rows"
          :key="row.key"
          class="rewards__row"
          data-test="rewards-row"
        >
          <div class="rewards__cost">
            <AInput
              v-model="row.cost"
              :label="t('twitchRewards.costLabel', { n: index + 1 })"
              :error="show(problems?.rows[row.key]?.cost)"
              inputmode="numeric"
              numeric
              size="sm"
              data-test="rewards-cost"
            />
          </div>
          <label class="rewards__color" :for="`${uid}-c-${row.key}`">
            <span class="a-visually-hidden">{{
              t('twitchRewards.colorLabel', { n: index + 1 })
            }}</span>
            <input
              :id="`${uid}-c-${row.key}`"
              v-model="row.color"
              type="color"
              class="rewards__swatch"
              data-test="rewards-color"
            />
          </label>
          <div class="rewards__preview">
            <span class="rewards__preview-label">{{ t('twitchRewards.titleLabel') }}</span>
            <span class="rewards__preview-title" data-test="rewards-title">{{
              renamedOnTwitch(row.cost) ?? titleText(row.cost)
            }}</span>
            <!-- The count is of the title Save sets: next to it, not next to a Twitch rename. -->
            <span
              v-if="!renamedOnTwitch(row.cost)"
              class="rewards__count a-num"
              :class="{ 'rewards__count--over': !!problems?.rows[row.key]?.title }"
              data-test="rewards-title-count"
              >{{ titleCount(row.cost) }}</span
            >
            <p
              v-if="renamedOnTwitch(row.cost)"
              class="rewards__renamed"
              data-test="rewards-renamed"
            >
              {{ t('twitchRewards.renamedOnTwitch', { title: titleText(row.cost) }) }}
              <span
                class="rewards__count a-num"
                :class="{ 'rewards__count--over': !!problems?.rows[row.key]?.title }"
                data-test="rewards-title-count"
                >{{ titleCount(row.cost) }}</span
              >
            </p>
            <p
              v-if="titleError(row.key)"
              class="rewards__error"
              role="alert"
              data-test="rewards-title-error"
            >
              {{ titleError(row.key) }}
            </p>
          </div>
          <div class="rewards__state">
            <ABadge :tone="stateOf(row.cost).tone" size="sm" data-test="rewards-state">{{
              stateOf(row.cost).text
            }}</ABadge>
            <span
              v-if="serverRow(row.cost)?.state === 'ok' && !serverRow(row.cost)?.enabled"
              class="rewards__flag"
              >{{ t('twitchRewards.hidden') }}</span
            >
            <span
              v-else-if="serverRow(row.cost)?.state === 'ok' && serverRow(row.cost)?.paused"
              class="rewards__flag"
              >{{ t('twitchRewards.paused') }}</span
            >
          </div>
          <AIconButton
            icon="trash"
            variant="ghost"
            size="sm"
            class="rewards__remove"
            :label="t('twitchRewards.remove', { title: titleText(row.cost) })"
            :disabled="draft.rows.length <= 1"
            data-test="rewards-remove"
            @click="removeRow(row.key)"
          />
          <p
            v-if="stateOf(row.cost).error"
            class="rewards__error rewards__row-error"
            data-test="rewards-row-error"
          >
            {{ stateOf(row.cost).error }}
          </p>
        </li>
      </ul>

      <div class="rewards__add">
        <AButton
          variant="secondary"
          size="sm"
          icon-start="plus"
          :disabled="draft.rows.length >= MaxRewards"
          data-test="rewards-add"
          @click="addRow"
        >
          {{ t('twitchRewards.add') }}
        </AButton>
        <span v-if="draft.rows.length >= MaxRewards" class="rewards__muted">{{
          t('twitchRewards.maxRewards', { max: MaxRewards })
        }}</span>
      </div>

      <div v-if="retiring.length" class="rewards__retiring" data-test="rewards-retiring">
        <p class="rewards__retiring-title">{{ t('twitchRewards.retiringTitle') }}</p>
        <p class="rewards__muted">{{ t('twitchRewards.retiringHint') }}</p>
        <ul>
          <li v-for="reward in retiring" :key="reward.cost" class="a-num">{{ reward.title }}</li>
        </ul>
      </div>

      <ASwitch
        v-model="draft.inputRequired"
        :label="t('twitchRewards.inputRequired')"
        :description="t('twitchRewards.inputRequiredHint')"
        data-test="rewards-input-required"
      />
      <AInput
        v-model="draft.prompt"
        :label="t('twitchRewards.prompt')"
        :error="show(problems?.prompt)"
        :hint="promptCount"
        data-test="rewards-prompt"
      />
      <ASwitch
        v-model="draft.bindToTimer"
        :label="t('twitchRewards.bindToTimer')"
        :description="t('twitchRewards.bindToTimerHint')"
        data-test="rewards-bind"
      />

      <div class="rewards__actions">
        <span v-if="dirty" class="rewards__muted">{{ t('twitchRewards.unsaved') }}</span>
        <AButtonRow stack align="end">
          <AButton v-if="dirty" variant="ghost" :disabled="saving" @click="reset">
            {{ t('twitchRewards.discard') }}
          </AButton>
          <AButton type="submit" :loading="saving" data-test="rewards-save">
            {{ t('twitchRewards.save') }}
          </AButton>
        </AButtonRow>
      </div>
    </form>
  </section>
</template>

<style scoped>
.rewards,
.rewards__form,
.rewards__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.rewards__title {
  font-family: var(--font-display);
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
}

.rewards__lead,
.rewards__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.rewards__color-all {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
}

.rewards__color {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
}

.rewards__color-label {
  font-weight: var(--font-weight-medium);
  font-size: var(--font-size-md);
}

.rewards__swatch {
  width: var(--control-height-sm);
  height: var(--control-height-sm);
  padding: var(--space-0-5);
  border: var(--border-width) solid var(--color-border-strong);
  border-radius: var(--radius-sm);
  background: var(--color-surface-2);
  cursor: pointer;
}

@media (pointer: coarse) {
  .rewards__swatch {
    width: var(--touch-target-min);
    height: var(--touch-target-min);
  }
}

/* Narrow: the colour and its button are two full rows. */
@media (max-width: 479px) {
  .rewards__color-all {
    flex-direction: column;
    align-items: stretch;
  }

  .rewards__color-all .rewards__color {
    justify-content: space-between;
  }
}

.rewards__rows {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

/* Cost, colour and bin in one line, what it becomes on Twitch in the next; all in one line where
   the list is wide enough. */
.rewards__row {
  display: grid;
  grid-template-areas:
    'cost color bin'
    'preview state state'
    'error error error';
  grid-template-columns: minmax(0, 1fr) auto auto;
  align-items: end;
  gap: var(--space-2);
  padding: var(--space-3);
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-md);
}

.rewards__cost {
  grid-area: cost;
}

.rewards__row .rewards__color {
  grid-area: color;
}

.rewards__remove {
  grid-area: bin;
}

@container (min-width: 520px) {
  .rewards__row {
    grid-template-areas:
      'cost color preview state bin'
      'error error error error error';
    grid-template-columns: 140px auto minmax(0, 1fr) auto auto;
    gap: var(--space-2) var(--space-3);
  }
}

.rewards__preview {
  display: flex;
  grid-area: preview;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--space-0-5) var(--space-2);
  min-width: 0;
}

.rewards__preview-label {
  flex: 1 1 100%;
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.rewards__preview-title {
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.rewards__renamed {
  flex: 1 1 100%;
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.rewards__count {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.rewards__count--over {
  color: var(--color-danger);
  font-weight: var(--font-weight-medium);
}

.rewards__state {
  grid-area: state;
  justify-self: end;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--space-0-5);
}

.rewards__flag {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.rewards__error {
  flex: 1 1 100%;
  color: var(--color-danger);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.rewards__add {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
}

.rewards__actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding-top: var(--space-2);
  border-top: var(--border-width) solid var(--color-border);
}

.rewards__actions > * {
  flex: 1 1 0;
}

@media (max-width: 640px) {
  .rewards__actions {
    flex-direction: column;
    align-items: stretch;
  }

  .rewards__actions > * {
    flex: none;
  }
}

.rewards__row-error {
  grid-area: error;
}

.rewards__retiring {
  padding: var(--space-3);
  border-radius: var(--radius-md);
  background: var(--color-surface-2);
}

.rewards__retiring-title {
  font-weight: var(--font-weight-medium);
}

.rewards__retiring ul {
  margin: var(--space-1) 0 0;
  padding-left: var(--space-5);
}
</style>
