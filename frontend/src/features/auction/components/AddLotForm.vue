<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AInput } from '@/shared/ui'
import { MaxLotNameLength } from '@/shared/api/contract'
import { useCommand } from '../useCommand'
import { checkAmount } from '../amountInput'

/** "Add a lot" form above the lot table (design 1): name and optional starting amount. */
const { t } = useI18n()
const { run, busy } = useCommand()

const name = ref('')
const amount = ref('')
const submitted = ref(false)
const nameInput = ref<InstanceType<typeof AInput>>()

const nameError = computed(() =>
  submitted.value && !name.value.trim() ? t('lots.nameRequired') : undefined,
)
const amountCheck = computed(() => checkAmount(amount.value, t, { min: 0, empty: 0 }))
const amountError = computed(() => (submitted.value ? amountCheck.value.error : undefined))

async function submit() {
  submitted.value = true
  if (nameError.value || amountCheck.value.error) return
  const payload: { name: string; amount?: number } = { name: name.value.trim() }
  if (amountCheck.value.value) payload.amount = amountCheck.value.value
  const result = await run('lot.add', payload)
  if (!result) return
  name.value = ''
  amount.value = ''
  submitted.value = false
  nameInput.value?.focus()
}

defineExpose({ focus: () => nameInput.value?.focus() })
</script>

<template>
  <form
    class="add-lot"
    :aria-label="t('lots.addForm')"
    novalidate
    data-test="add-lot-form"
    @submit.prevent="submit"
  >
    <div class="add-lot__name">
      <AInput
        ref="nameInput"
        v-model="name"
        :label="t('lots.nameLabel')"
        hide-label
        :placeholder="t('lots.namePlaceholder')"
        :error="nameError"
        :maxlength="MaxLotNameLength"
        size="sm"
        data-test="add-lot-name"
      />
    </div>
    <div class="add-lot__amount">
      <AInput
        v-model="amount"
        :label="t('lots.amountLabel')"
        hide-label
        :placeholder="t('lots.amountPlaceholder')"
        :error="amountError"
        inputmode="numeric"
        numeric
        size="sm"
        data-test="add-lot-amount"
      />
    </div>
    <AButton type="submit" size="sm" icon-start="plus" :loading="busy" data-test="add-lot-submit">
      {{ t('lots.submit') }}
    </AButton>
  </form>
</template>

<style scoped>
.add-lot {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: var(--space-2);
  padding: var(--space-2);
  border: 1px dashed var(--color-border-strong);
  border-radius: var(--radius-md);
}

.add-lot__name {
  flex: 1 1 240px;
}

.add-lot__amount {
  flex: 0 0 120px;
}
</style>
