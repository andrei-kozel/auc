<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AModal } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import { CodeConflict } from '@/shared/api/generated/dto'
import { useAuctionStore } from '../store'
import { useCommand } from '../useCommand'
import { topLots } from '../derive'

/**
 * Ends the auction (M1-08): by the top lot (on a tie, one of the tied lots) or without a
 * winner. The server checks the winner still has the highest effective amount.
 */
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
const fmt = useFormat()
const store = useAuctionStore()
const { run, busy } = useCommand()

const none = '__none__'
const choice = ref<string>(none)
const top = computed(() => topLots(store.orderedLots))

watch(open, (isOpen) => {
  if (isOpen) choice.value = top.value[0]?.id ?? none
})

// The top can change while the dialog is open; keep the choice valid.
watch(top, (lots) => {
  if (choice.value !== none && !lots.some((lot) => lot.id === choice.value))
    choice.value = lots[0]?.id ?? none
})

function chanceText(lotId: string): string {
  const chance = store.chance(lotId)
  return chance === null ? '—' : fmt.pct(chance)
}

async function confirm() {
  const winnerLotId = choice.value === none ? null : choice.value
  const result = await run(
    'auction.end',
    { winnerLotId },
    { errors: { [CodeConflict]: t('endAuction.conflict') } },
  )
  if (result) open.value = false
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('endAuction.title')"
    :description="t('endAuction.description')"
    :close-label="t('endAuction.close')"
    icon="flag"
    icon-tone="danger"
    :persistent="busy"
  >
    <form class="end" data-test="end-auction-form" @submit.prevent="confirm">
      <fieldset class="end__choices">
        <legend class="end__legend">{{ t('endAuction.winnerLegend') }}</legend>
        <p v-if="top.length > 1" class="end__note">{{ t('endAuction.tie') }}</p>
        <p v-else-if="top.length === 0" class="end__note">{{ t('endAuction.noTop') }}</p>
        <label v-for="lot in top" :key="lot.id" class="end__option" data-test="end-option">
          <input v-model="choice" type="radio" name="winner" :value="lot.id" />
          <span class="a-num">
            {{
              t('endAuction.topLot', {
                name: lot.name,
                amount: fmt.num(lot.effective),
                chance: chanceText(lot.id),
              })
            }}
          </span>
        </label>
        <label class="end__option" data-test="end-option-none">
          <input v-model="choice" type="radio" name="winner" :value="none" />
          <span>
            {{ t('endAuction.noWinner') }}
            <span class="end__hint">{{ t('endAuction.noWinnerHint') }}</span>
          </span>
        </label>
      </fieldset>
      <div class="end__actions">
        <AButton variant="ghost" :disabled="busy" @click="open = false">{{
          t('endAuction.cancel')
        }}</AButton>
        <AButton type="submit" variant="danger-solid" :loading="busy" data-test="end-confirm">
          {{ t('endAuction.confirm') }}
        </AButton>
      </div>
    </form>
  </AModal>
</template>

<style scoped>
.end {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.end__choices {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  border: 0;
}

.end__legend {
  margin-bottom: var(--space-1);
  font-weight: var(--font-weight-semibold);
}

.end__note,
.end__hint {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.end__hint {
  display: block;
}

.end__option {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2-5);
  padding: var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  cursor: pointer;
}

.end__option:has(input:checked) {
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
}

.end__option input {
  margin-top: 3px;
  accent-color: var(--color-accent);
}

.end__actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
}
</style>
