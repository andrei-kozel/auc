<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, ACheckbox, AInput, AModal } from '@/shared/ui'
import { MaxMergeSources, type Lot } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { matchesSearch } from '../derive'
import { useCommand } from '../useCommand'
import { useInlineForms } from '../useBoardLayout'
import { useSettingsStore } from '@/features/settings/store'

/**
 * Merges lots into a target (M1-06, not in the UI design): the sources disappear and their
 * bid records move into the target, so no bid is lost.
 */
const props = defineProps<{ target: Lot | undefined; lots: Lot[] }>()
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
/** With a mouse the first field has the focus; on a phone it would bring up the keyboard. */
const inlineForms = useInlineForms()
const fmt = useFormat()
const { run, busy } = useCommand()
const hideAmounts = computed(() => useSettingsStore().effectiveHideAmounts)

const query = ref('')
const selected = ref<Set<string>>(new Set())

const others = computed(() => props.lots.filter((lot) => lot.id !== props.target?.id))
const shown = computed(() => others.value.filter((lot) => matchesSearch(lot, query.value)))
const chosen = computed(() => others.value.filter((lot) => selected.value.has(lot.id)))
const moved = computed(() => chosen.value.reduce((sum, lot) => sum + lot.total, 0))
const tooMany = computed(() => chosen.value.length > MaxMergeSources)
const canApply = computed(() => chosen.value.length > 0 && !tooMany.value && !busy.value)

watch(open, (isOpen) => {
  if (!isOpen) return
  query.value = ''
  selected.value = new Set()
})

function toggle(lotId: string, on: boolean) {
  const next = new Set(selected.value)
  if (on) next.add(lotId)
  else next.delete(lotId)
  selected.value = next
}

async function apply() {
  if (!props.target || !canApply.value) return
  const result = await run('lot.merge', {
    targetLotId: props.target.id,
    sourceLotIds: chosen.value.map((lot) => lot.id),
  })
  if (result) open.value = false
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('merge.title', { name: target?.name ?? '' })"
    :description="t('merge.description', { name: target?.name ?? '' })"
    :close-label="t('merge.close')"
    :initial-focus="inlineForms ? `input` : undefined"
    size="md"
    icon="split"
    :persistent="busy"
  >
    <div class="merge">
      <AInput
        v-model="query"
        :label="t('merge.search')"
        type="search"
        icon-start="search"
        size="sm"
      />
      <p v-if="others.length === 0" class="merge__muted">{{ t('merge.none') }}</p>
      <fieldset v-else class="merge__list">
        <legend class="a-visually-hidden">{{ t('merge.sourcesLabel') }}</legend>
        <ACheckbox
          v-for="lot in shown"
          :key="lot.id"
          :model-value="selected.has(lot.id)"
          data-test="merge-option"
          @update:model-value="(on: boolean) => toggle(lot.id, on)"
        >
          <span class="merge__option">
            <span class="merge__number a-lot-number">#{{ lot.number }}</span>
            <span class="merge__name">{{ lot.name }}</span>
            <span class="merge__amount a-num" :class="{ 'a-hidden-amount': hideAmounts }">{{
              fmt.amount(lot.total, hideAmounts)
            }}</span>
          </span>
        </ACheckbox>
      </fieldset>
      <!-- Amounts in here are already masked; blurring would hide the count and lot name too. -->
      <p class="merge__summary a-num" aria-live="polite">
        {{ t('merge.selected', { count: chosen.length, amount: fmt.amount(moved, hideAmounts) }) }}
        <template v-if="target && chosen.length">
          ·
          {{
            t('merge.result', {
              name: target.name,
              amount: fmt.amount(target.total + moved, hideAmounts),
            })
          }}
        </template>
      </p>
      <p v-if="tooMany" class="merge__error" role="alert">
        {{ t('merge.tooMany', { max: MaxMergeSources }) }}
      </p>
    </div>

    <template #footer>
      <AButtonRow stack align="end">
        <AButton variant="ghost" :disabled="busy" @click="open = false">{{
          t('merge.cancel')
        }}</AButton>
        <AButton :disabled="!canApply" :loading="busy" data-test="merge-apply" @click="apply">
          {{ t('merge.apply', { lots: fmt.count('lots', chosen.length) }) }}
        </AButton>
      </AButtonRow>
    </template>
  </AModal>
</template>

<style scoped>
.merge {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.merge__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  max-height: 320px;
  margin: 0;
  padding: 0;
  position: relative;
  overflow-y: auto;
  border: 0;
}

.merge__option {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.merge__number {
  color: var(--color-text-2);
  font-weight: var(--font-weight-medium);
}

.merge__name {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
}

.merge__amount {
  font-weight: var(--font-weight-medium);
}

.merge__summary,
.merge__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.merge__error {
  color: var(--color-danger);
  font-size: var(--font-size-md);
}

/* The sheet scrolls already: no second scroll area inside it. */
@media (max-width: 640px) {
  .merge__list {
    max-height: none;
    overflow-y: visible;
  }
}
</style>
