<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AInput, ASpinner } from '@/shared/ui'
import { MaxLotNameLength } from '@/shared/api/contract'
import { useCommand } from '../useCommand'
import { useFormat } from '@/shared/i18n/format'
import { checkAmount } from '../amountInput'
import { useShortcuts } from '../shortcuts'
import { useCapabilities } from '../useCapabilities'

/**
 * "Add a lot" form above the lot table (design 1): name and optional starting amount. In a `sheet`
 * on a phone (PG-08) the button is the sheet's own, with `formId`, and `done` closes it once the
 * lot is in and no other was started.
 */
defineProps<{ sheet?: boolean; formId?: string }>()
const emit = defineEmits<{ done: [] }>()
const { t } = useI18n()
const { shortcutTitle } = useShortcuts()
const fmt = useFormat()
const { run, busy } = useCommand()
const caps = useCapabilities()
/** A first amount needs changeAmounts as well as editLots (M4-03); without it, names only. */
const withAmount = computed(() => caps.canCommand('lot.add', { amount: true }))

const name = ref('')
const amount = ref('')
const submitted = ref(false)
const nameInput = ref<InstanceType<typeof AInput>>()

const nameError = computed(() =>
  submitted.value && !name.value.trim() ? t('lots.nameRequired') : undefined,
)
const amountCheck = computed(() => checkAmount(amount.value, t, { min: 0, empty: 0, num: fmt.num }))
const amountError = computed(() => (submitted.value ? amountCheck.value.error : undefined))

async function submit() {
  submitted.value = true
  if (nameError.value || (withAmount.value && amountCheck.value.error)) return
  const payload: { name: string; amount?: number } = { name: name.value.trim() }
  if (withAmount.value && amountCheck.value.value) payload.amount = amountCheck.value.value
  // Clear at once so the next lot can be typed (and sent) while this one is in flight.
  const sent = { name: name.value, amount: amount.value }
  name.value = ''
  amount.value = ''
  submitted.value = false
  nameInput.value?.focus()
  const result = await run('lot.add', payload)
  // Failed: give the text back, unless the user has started typing the next lot.
  if (!result && name.value === '' && amount.value === '') {
    name.value = sent.name
    amount.value = sent.amount
  }
  if (result && !name.value && !amount.value) emit('done')
}

defineExpose({ focus: () => nameInput.value?.focus() })
</script>

<template>
  <div class="add-lot-box">
    <form
      :id="formId"
      class="add-lot"
      :class="{ 'add-lot--sheet': sheet }"
      :aria-label="t('lots.addForm')"
      novalidate
      data-test="add-lot-form"
      @submit.prevent="submit"
    >
      <div class="add-lot__name" :title="shortcutTitle(t('lots.nameLabel'), 'focusAddLot')">
        <AInput
          ref="nameInput"
          v-model="name"
          :label="t('lots.nameLabel')"
          :hide-label="!sheet"
          :placeholder="t('lots.namePlaceholder')"
          :error="nameError"
          :maxlength="MaxLotNameLength"
          size="sm"
          data-test="add-lot-name"
        />
      </div>
      <div v-if="withAmount" class="add-lot__amount">
        <AInput
          v-model="amount"
          :label="t('lots.amountLabel')"
          :hide-label="!sheet"
          :placeholder="t('lots.amountPlaceholder')"
          :error="amountError"
          inputmode="numeric"
          numeric
          size="sm"
          data-test="add-lot-amount"
        />
      </div>
      <!-- Never disabled while busy: Enter must keep working for quick successive adds. -->
      <AButton
        v-if="!sheet"
        type="submit"
        variant="secondary"
        size="sm"
        icon-start="plus"
        class="add-lot__submit"
        data-test="add-lot-submit"
      >
        {{ t('lots.submit') }}
      </AButton>
      <ASpinner v-if="busy" :size="14" :label="t('lots.adding')" class="add-lot__busy" />
    </form>
  </div>
</template>

<style scoped>
.add-lot-box {
  container-type: inline-size;
}

.add-lot {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: var(--space-2);
  padding: var(--space-2);
  border: 1px dashed var(--color-border-strong);
  border-radius: var(--radius-md);
}

.add-lot--sheet {
  padding: 0;
  border: 0;
}

.add-lot__name {
  flex: 1 1 240px;
  min-width: 0;
}

.add-lot__busy {
  align-self: center;
}

.add-lot__amount {
  flex: 0 0 120px;
  min-width: 0;
}

/* Half a window: still one line, the amount with less room (DT-06). */
@container (max-width: 559px) {
  .add-lot__name {
    flex-basis: 140px;
  }

  .add-lot__amount {
    flex-basis: 92px;
  }

  /* In a phone's sheet each field has its label and the whole line (UX-18). */
  .add-lot--sheet > .add-lot__name,
  .add-lot--sheet > .add-lot__amount {
    flex: 1 1 100%;
  }
}
</style>
