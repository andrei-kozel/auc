<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ABanner,
  AButton,
  AIconButton,
  ASegmented,
  ASkeleton,
  AStepper,
  ATextarea,
  useFocusRecovery,
  useToast,
} from '@/shared/ui'
import type { AIRule } from '@/shared/api/generated/dto'
import { aiApi } from '../api'
import {
  MaxRuleLength,
  MaxRules,
  MaxWeight,
  MinWeight,
  newRule,
  ruleText,
  rulesDraft,
  rulesToWrite,
  type AIKind,
  type RulesDraft,
} from '../rules'
import { useVersionedDraft } from '../useVersionedDraft'
import DraftBar from './DraftBar.vue'

/** The rules for one type of title, in the streamer's own words (M6-05); saved on their own. */
const props = defineProps<{ kind: AIKind }>()
const emit = defineEmits<{ dirty: [value: boolean] }>()

const { t } = useI18n()
const toast = useToast()

const { status, saving, draft, dirty, remoteChanged, load, save, discard, useTheirs, keepMine } =
  useVersionedDraft<RulesDraft>({
    load: async () => rulesDraft(await aiApi.rules(props.kind)),
    save: async (d) =>
      rulesDraft(await aiApi.saveRules(props.kind, { version: d.version, rules: rulesToWrite(d) })),
    shape: rulesToWrite,
    saved: () => t('aiSettings.rulesSaved'),
  })
onMounted(load)
watch(dirty, (value) => emit('dirty', value))

const rules = computed(() => draft.value?.rules ?? [])
const full = computed(() => rules.value.length >= MaxRules)
/** Empty rules are pointed out once the person tried to save. */
const tried = ref(false)

const kinds = computed(() => [
  { value: 'soft' as const, label: t('aiSettings.soft') },
  { value: 'hard' as const, label: t('aiSettings.hard') },
])

const list = ref<HTMLElement>()
const addButton = ref<InstanceType<typeof AButton>>()
useFocusRecovery(list, 'li', rules, () => addButton.value?.$el as HTMLElement | undefined)

function errorOf(rule: AIRule): string | undefined {
  return tried.value && !ruleText(rule) ? t('aiSettings.ruleEmpty') : undefined
}

async function add() {
  if (!draft.value || full.value) return
  draft.value.rules.push(newRule())
  tried.value = false
  await nextTick()
  list.value?.querySelector<HTMLElement>('li:last-child textarea')?.focus()
}

function remove(id: string) {
  if (draft.value) draft.value.rules = draft.value.rules.filter((rule) => rule.id !== id)
}

async function submit() {
  tried.value = true
  if (rules.value.some((rule) => !ruleText(rule))) {
    toast.show({ message: t('aiSettings.fixErrors'), tone: 'danger' })
    return
  }
  await save()
}
</script>

<template>
  <ABanner v-if="status === 'error'" tone="danger" compact>
    {{ t('aiSettings.rulesLoadFailed') }}
    <template #actions>
      <AButton variant="secondary" size="sm" @click="load">{{ t('common.retry') }}</AButton>
    </template>
  </ABanner>

  <div
    v-else-if="status === 'loading'"
    class="ai-rules"
    role="status"
    aria-busy="true"
    :aria-label="t('aiSettings.rulesLoading')"
  >
    <ASkeleton v-for="n in 2" :key="n" shape="block" height="44px" />
  </div>

  <form v-else class="ai-rules" novalidate :data-test="`ai-rules-${kind}`" @submit.prevent="submit">
    <p v-if="rules.length === 0" class="ai-rules__muted" data-test="ai-no-rules">
      {{ t('aiSettings.noRules') }}
    </p>
    <ul v-else ref="list" class="ai-rules__list">
      <li v-for="(rule, index) in rules" :key="rule.id" class="ai-rules__rule" data-test="ai-rule">
        <div class="ai-rules__head">
          <div class="ai-rules__text">
            <ATextarea
              v-model="rule.text"
              :label="t('aiSettings.rule', { n: index + 1 })"
              :placeholder="t(`aiSettings.rulePlaceholder.${kind}`)"
              :maxlength="MaxRuleLength"
              :error="errorOf(rule)"
              :rows="2"
              resize="none"
              data-test="ai-rule-text"
            />
          </div>
          <AIconButton
            icon="trash"
            variant="ghost"
            :label="t('aiSettings.removeRule', { n: index + 1 })"
            data-test="ai-rule-remove"
            @click="remove(rule.id)"
          />
        </div>
        <div class="ai-rules__controls">
          <ASegmented
            :model-value="rule.hard ? 'hard' : 'soft'"
            :options="kinds"
            :label="t('aiSettings.ruleKind', { n: index + 1 })"
            size="sm"
            data-test="ai-rule-kind"
            @update:model-value="(value) => (rule.hard = value === 'hard')"
          />
          <p v-if="rule.hard" class="ai-rules__muted ai-rules__hint">
            {{ t('aiSettings.hardHint') }}
          </p>
          <div v-else class="ai-rules__weight">
            <AStepper
              v-model="rule.weight"
              :label="t('aiSettings.weight')"
              :decrease-label="t('aiSettings.lower')"
              :increase-label="t('aiSettings.higher')"
              :min="MinWeight"
              :max="MaxWeight"
              data-test="ai-rule-weight"
            />
          </div>
        </div>
      </li>
    </ul>

    <div class="ai-rules__add">
      <AButton
        ref="addButton"
        variant="secondary"
        size="sm"
        icon-start="plus"
        :soft-disabled="full"
        data-test="ai-rule-add"
        @click="add"
      >
        {{ t('aiSettings.addRule') }}
      </AButton>
      <span v-if="full" class="ai-rules__muted">{{
        t('aiSettings.maxRules', { max: MaxRules })
      }}</span>
    </div>

    <DraftBar
      :dirty="dirty"
      :saving="saving"
      :remote-changed="remoteChanged"
      :save-label="t('aiSettings.saveRules')"
      @save="submit"
      @discard="discard"
      @use-theirs="useTheirs"
      @keep-mine="keepMine"
    />
  </form>
</template>

<style scoped>
.ai-rules {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.ai-rules__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.ai-rules__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  margin: 0;
  padding: 0;
  list-style: none;
}

.ai-rules__rule {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-3);
  border: var(--border-width) solid var(--color-border);
  border-radius: var(--radius-inner);
}

.ai-rules__head {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
}

.ai-rules__text {
  flex: 1 1 auto;
  min-width: 0;
}

/* Grows with a long rule where the browser can; elsewhere the field scrolls. */
.ai-rules__text :deep(textarea) {
  field-sizing: content;
}

.ai-rules__controls {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: var(--space-2) var(--space-4);
}

.ai-rules__hint {
  flex: 1 1 200px;
  align-self: center;
}

.ai-rules__weight {
  width: 160px;
}

.ai-rules__add {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
}
</style>
