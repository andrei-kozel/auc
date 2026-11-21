<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AInput, ASpinner } from '@/shared/ui'
import { MaxMessageLength, MaxNicknameLength } from '@/shared/api/contract'
import { useCommand } from '../useCommand'
import { useFormat } from '@/shared/i18n/format'
import { checkAmount } from '../amountInput'

/** Manual queue entry (M1-02): nickname, message, amount → `queue.add`. */
const { t } = useI18n()
const fmt = useFormat()
const { run, busy } = useCommand()

const nickname = ref('')
const message = ref('')
const amount = ref('')
const tried = ref(false)
const first = ref<InstanceType<typeof AInput>>()

const amountCheck = computed(() => checkAmount(amount.value, t, { min: 1, num: fmt.num }))

async function submit() {
  tried.value = true
  const value = amountCheck.value.value
  if (value === undefined) return
  const payload = { nickname: nickname.value.trim(), message: message.value.trim(), amount: value }
  // Clear at once so the next bid can be typed (and sent) while this one is in flight.
  const sent = { nickname: nickname.value, message: message.value, amount: amount.value }
  nickname.value = ''
  message.value = ''
  amount.value = ''
  tried.value = false
  first.value?.focus()
  const result = await run('queue.add', payload)
  // Failed: give the text back, unless the user has started typing the next bid.
  if (!result && !nickname.value && !message.value && !amount.value) {
    nickname.value = sent.nickname
    message.value = sent.message
    amount.value = sent.amount
  }
}

defineExpose({ focus: () => first.value?.focus() })
</script>

<template>
  <form
    class="queue-add"
    :aria-label="t('queue.addForm')"
    novalidate
    data-test="queue-add-form"
    @submit.prevent="submit"
  >
    <div class="queue-add__row">
      <div class="queue-add__nick">
        <AInput
          ref="first"
          v-model="nickname"
          :label="t('queue.nickname')"
          :placeholder="t('queue.nicknamePlaceholder')"
          :maxlength="MaxNicknameLength"
          size="sm"
          data-test="queue-add-nickname"
        />
      </div>
      <div class="queue-add__amount">
        <AInput
          v-model="amount"
          :label="t('queue.amount')"
          :error="tried ? amountCheck.error : undefined"
          inputmode="numeric"
          numeric
          size="sm"
          data-test="queue-add-amount"
        />
      </div>
    </div>
    <AInput
      v-model="message"
      :label="t('queue.message')"
      :maxlength="MaxMessageLength"
      size="sm"
      data-test="queue-add-message"
    />
    <div class="queue-add__submit">
      <!-- Never disabled while busy: Enter must keep working for quick successive bids. -->
      <AButton type="submit" size="sm" icon-start="plus" data-test="queue-add-submit">
        {{ t('queue.submit') }}
      </AButton>
      <ASpinner v-if="busy" :size="14" :label="t('lots.adding')" />
    </div>
  </form>
</template>

<style scoped>
.queue-add {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  border: 1px dashed var(--color-border-strong);
  border-radius: var(--radius-inner);
}

.queue-add__submit {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.queue-add__submit > :first-child {
  flex: 1 1 auto;
}

.queue-add__row {
  display: flex;
  gap: var(--space-2);
}

.queue-add__nick {
  flex: 1 1 auto;
  min-width: 0;
}

.queue-add__amount {
  flex: 0 0 110px;
}
</style>
