<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABanner,
  AButton,
  AInput,
  AProgress,
  ASkeleton,
  AStepper,
  ASwitch,
  ATabs,
  useToast,
} from '@/shared/ui'
import type { AISettings, AIStatus } from '@/shared/api/generated/dto'
import { useFormat } from '@/shared/i18n/format'
import { checkAmount } from '@/features/auction/amountInput'
import SettingRow from '@/features/settings/components/SettingRow.vue'
import { aiApi } from '../api'
import { AIKinds, type AIKind } from '../rules'
import { useVersionedDraft } from '../useVersionedDraft'
import AIRulesEditor from './AIRulesEditor.vue'
import DraftBar from './DraftBar.vue'

/**
 * Settings → AI checks (M6-05, m6-design §8). Shown only while the operator offers AI
 * (`status.available`, read by the settings page). Settings and each type's rules save on their
 * own, each with its version. Without the plan it says what the feature does.
 */
const props = defineProps<{ status: AIStatus }>()
const emit = defineEmits<{ dirty: [edited: boolean] }>()

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()

/** The settings as edited: the smallest amount stays text until it is saved. */
interface Draft extends Omit<AISettings, 'minAmount'> {
  minAmount: string
}
const amountOf = (text: string) => checkAmount(text, t, { min: 0, empty: 0, num: fmt.num })
const toDraft = (s: AISettings): Draft => ({ ...s, minAmount: String(s.minAmount) })
const shape = (d: Draft): Omit<AISettings, 'version' | 'minAmount'> & { minAmount: unknown } => ({
  on: d.on,
  addFrom: d.addFrom,
  rejectUpTo: d.rejectUpTo,
  autoRefund: d.autoRefund,
  minAmount: amountOf(d.minAmount).value ?? d.minAmount,
})

const settings = useVersionedDraft<Draft>({
  load: async () => toDraft(await aiApi.settings()),
  save: async (d) =>
    toDraft(
      await aiApi.saveSettings({
        version: d.version,
        on: d.on,
        addFrom: d.addFrom,
        rejectUpTo: d.rejectUpTo,
        minAmount: amountOf(d.minAmount).value ?? 0,
        autoRefund: d.autoRefund,
      }),
    ),
  shape,
  // Field by field; the two scores go together, since one limits the other.
  merge: (base, mine, theirs) => ({
    ...theirs,
    ...(mine.on !== base.on ? { on: mine.on } : {}),
    ...(mine.addFrom !== base.addFrom || mine.rejectUpTo !== base.rejectUpTo
      ? { addFrom: mine.addFrom, rejectUpTo: mine.rejectUpTo }
      : {}),
    ...(mine.minAmount !== base.minAmount ? { minAmount: mine.minAmount } : {}),
    ...(mine.autoRefund !== base.autoRefund ? { autoRefund: mine.autoRefund } : {}),
  }),
  saved: () => t('aiSettings.saved'),
})
const { status: loadStatus, saving, draft, dirty, remoteChanged, load } = settings

onMounted(() => {
  if (props.status.inPlan) void load()
})

const minAmountError = computed(() =>
  draft.value ? amountOf(draft.value.minAmount).error : undefined,
)

async function save() {
  if (minAmountError.value) {
    toast.show({ message: t('aiSettings.fixErrors'), tone: 'danger' })
    return
  }
  await settings.save()
}

/** What each score leads to, in words, from the two numbers above. */
const outcomes = computed(() => {
  if (!draft.value) return []
  const { addFrom, rejectUpTo } = draft.value
  const from = rejectUpTo + 1
  const to = addFrom - 1
  return [
    addFrom === 10 ? t('aiSettings.addSummaryTop') : t('aiSettings.addSummary', { from: addFrom }),
    ...(from > to
      ? []
      : [
          from === to
            ? t('aiSettings.reviewSummaryOne', { from })
            : t('aiSettings.reviewSummary', { from, to }),
        ]),
    rejectUpTo === 1
      ? t('aiSettings.rejectSummaryOne')
      : t('aiSettings.rejectSummary', { to: rejectUpTo }),
  ]
})

const usedText = computed(() =>
  t('aiSettings.used', { used: fmt.num(props.status.used), total: fmt.num(props.status.total) }),
)

// ── Rules: one editor per type, loaded when its tab is first opened and kept with its edits ──
const kind = ref<AIKind>('games')
const opened = reactive(new Set<AIKind>(['games']))
const tab = computed<AIKind>({
  get: () => kind.value,
  set: (value) => {
    opened.add(value)
    kind.value = value
  },
})
const tabs = computed(() => AIKinds.map((id) => ({ id, label: t(`auctionTypes.${id}`) })))
const unsaved = reactive(new Set<AIKind>())
function setUnsaved(id: AIKind, dirtyNow: boolean) {
  if (dirtyNow) unsaved.add(id)
  else unsaved.delete(id)
}
// The settings list on a phone names the sections with unsaved edits.
watch(
  () => dirty.value || unsaved.size > 0,
  (edited) => emit('dirty', edited),
)
/** Edits on the other tabs are easy to forget: they are named. */
const unsavedElsewhere = computed(() =>
  AIKinds.filter((id) => id !== kind.value && unsaved.has(id))
    .map((id) => t(`auctionTypes.${id}`))
    .join(', '),
)
</script>

<template>
  <section id="ai" class="settings__card" aria-labelledby="settings-ai" data-test="ai-section">
    <h2 id="settings-ai" class="settings__h2 ai__h2">{{ t('aiSettings.title') }}</h2>
    <p class="ai__muted">{{ t('aiSettings.lead') }}</p>
    <p class="ai__privacy" data-test="ai-privacy">{{ t('aiSettings.privacy') }}</p>

    <ABanner v-if="!status.inPlan" tone="info" icon="sparkle" data-test="ai-needs-pro">
      {{ t('aiSettings.needsPro') }}
    </ABanner>

    <template v-else>
      <div class="ai__usage" data-test="ai-usage">
        <p class="a-num">{{ usedText }}</p>
        <AProgress
          :value="status.used"
          :max="Math.max(status.total, 1)"
          :label="t('aiSettings.usage')"
          :value-text="usedText"
          :tone="status.used >= status.total ? 'warning' : 'accent'"
        />
        <p class="ai__muted">
          {{
            status.resetsAt
              ? t('aiSettings.resets', { date: fmt.date(status.resetsAt) })
              : t('aiSettings.trialTotal')
          }}
        </p>
      </div>

      <ABanner v-if="loadStatus === 'error'" tone="danger">
        {{ t('aiSettings.loadFailed') }}
        <template #actions>
          <AButton variant="secondary" size="sm" data-test="ai-retry" @click="load">{{
            t('common.retry')
          }}</AButton>
        </template>
      </ABanner>

      <div
        v-else-if="loadStatus === 'loading'"
        class="ai__form"
        role="status"
        aria-busy="true"
        :aria-label="t('aiSettings.loading')"
      >
        <ASkeleton v-for="n in 3" :key="n" shape="block" height="44px" />
      </div>

      <form
        v-else-if="draft"
        class="ai__form"
        novalidate
        data-test="ai-settings"
        @submit.prevent="save"
      >
        <SettingRow>
          <ASwitch
            v-model="draft.on"
            :label="t('aiSettings.on')"
            :description="t('aiSettings.onHint')"
            data-test="ai-on"
          />
        </SettingRow>
        <SettingRow>
          <div role="group" aria-labelledby="ai-scores" class="ai__scores">
            <h3 id="ai-scores" class="ai__label">{{ t('aiSettings.scores') }}</h3>
            <p class="ai__muted">{{ t('aiSettings.scoresHint') }}</p>
            <div class="ai__steppers">
              <!-- Each number ends where the other begins, so 1 ≤ reject < add ≤ 10 always holds. -->
              <AStepper
                v-model="draft.addFrom"
                :label="t('aiSettings.addFrom')"
                :decrease-label="t('aiSettings.lower')"
                :increase-label="t('aiSettings.higher')"
                :min="draft.rejectUpTo + 1"
                :max="10"
                data-test="ai-add-from"
              />
              <AStepper
                v-model="draft.rejectUpTo"
                :label="t('aiSettings.rejectUpTo')"
                :decrease-label="t('aiSettings.lower')"
                :increase-label="t('aiSettings.higher')"
                :min="1"
                :max="draft.addFrom - 1"
                data-test="ai-reject-up-to"
              />
            </div>
            <ul class="ai__outcomes" data-test="ai-outcomes">
              <li v-for="line in outcomes" :key="line">{{ line }}</li>
            </ul>
          </div>
        </SettingRow>
        <SettingRow :title="t('aiSettings.minAmount')" :description="t('aiSettings.minAmountHint')">
          <AInput
            v-model="draft.minAmount"
            :label="t('aiSettings.minAmount')"
            hide-label
            :error="minAmountError"
            inputmode="numeric"
            numeric
            data-test="ai-min-amount"
          />
        </SettingRow>
        <SettingRow v-if="status.autoRefund">
          <ASwitch
            v-model="draft.autoRefund"
            :label="t('aiSettings.autoRefund')"
            :description="t('aiSettings.autoRefundHint')"
            data-test="ai-auto-refund"
          />
          <ABanner
            v-if="draft.autoRefund"
            tone="warning"
            icon="alert-triangle"
            compact
            data-test="ai-auto-refund-warning"
          >
            {{ t('aiSettings.autoRefundWarning') }}
          </ABanner>
        </SettingRow>
        <DraftBar
          :dirty="dirty"
          :saving="saving"
          :remote-changed="remoteChanged"
          :save-label="t('aiSettings.save')"
          @save="save"
          @discard="settings.discard"
          @use-theirs="settings.useTheirs"
          @keep-mine="settings.keepMine"
        />
      </form>

      <div class="ai__rules">
        <h3 class="ai__h3">{{ t('aiSettings.rules') }}</h3>
        <p class="ai__muted">{{ t('aiSettings.rulesHint') }}</p>
        <ATabs v-model="tab" :tabs="tabs" :label="t('aiSettings.rulesTabs')" data-test="ai-tabs">
          <template v-for="id in AIKinds" :key="id" #[id]>
            <AIRulesEditor
              v-if="opened.has(id)"
              :kind="id"
              @dirty="(value) => setUnsaved(id, value)"
            />
          </template>
        </ATabs>
        <p v-if="unsavedElsewhere" class="ai__unsaved" role="status" data-test="ai-unsaved">
          {{ t('aiSettings.rulesUnsaved', { types: unsavedElsewhere }) }}
        </p>
        <p class="ai__muted ai__note">{{ t('aiSettings.rulesNote') }}</p>
      </div>
    </template>
  </section>
</template>

<style scoped>
/* SettingsView's scoped .settings__h2 does not reach into this component. */
.ai__h2 {
  padding-bottom: var(--space-3);
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
}

.ai__muted {
  color: var(--color-text-2);
}

.ai__privacy {
  padding: var(--space-3) 0 var(--space-4);
  font-weight: var(--font-weight-medium);
}

.ai__usage {
  display: flex;
  flex-direction: column;
  gap: var(--space-1-5);
  padding-bottom: var(--space-4);
}

.ai__form {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.ai__scores {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.ai__label {
  font-size: var(--font-size-base);
  font-weight: var(--font-weight-medium);
}

.ai__steppers {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
  gap: var(--space-3) var(--space-5);
  max-width: 560px;
}

.ai__outcomes {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin: 0;
  padding: 0;
  color: var(--color-text-2);
  list-style: none;
}

.ai__rules {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin-top: var(--space-4);
  padding-top: var(--space-4);
  border-top: var(--border-width) solid var(--color-border);
}

.ai__h3 {
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-medium);
}

.ai__unsaved {
  color: var(--color-warning);
  font-weight: var(--font-weight-medium);
}

.ai__note {
  font-size: var(--font-size-md);
}
</style>
