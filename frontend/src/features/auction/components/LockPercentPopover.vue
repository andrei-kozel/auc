<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AIconButton, APopover } from '@/shared/ui'
import type { Lot } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import LockForm from './LockForm.vue'

/** The table row's lock button (M1-07) with its form. */
const props = defineProps<{ lot: Lot; hideAmounts?: boolean }>()

const { t } = useI18n()
const fmt = useFormat()

const open = ref(false)
const locked = computed(() => props.lot.lockedBp !== undefined)
const label = computed(() =>
  locked.value && props.hideAmounts
    ? t('lock.openLockedHidden', { name: props.lot.name })
    : locked.value
      ? t('lock.openLocked', {
          name: props.lot.name,
          percent: fmt.pct((props.lot.lockedBp ?? 0) / 100),
        })
      : t('lock.open', { name: props.lot.name }),
)
</script>

<template>
  <APopover v-model:open="open" :label="t('lock.title')" placement="bottom-end" :width="300">
    <template #trigger="{ toggle, triggerProps }">
      <AIconButton
        icon="lock"
        variant="ghost"
        size="sm"
        class="lock__trigger"
        :class="{ 'lock__trigger--on': locked }"
        :label="label"
        :pressed="locked"
        v-bind="triggerProps"
        data-test="lot-lock"
        @click="toggle"
      />
    </template>
    <template #default="{ close }">
      <div class="lock">
        <p class="lock__title">{{ t('lock.title') }}</p>
        <LockForm :lot="lot" :hide-amounts="hideAmounts" @done="close" />
      </div>
    </template>
  </APopover>
</template>

<style scoped>
.lock__trigger--on {
  background: var(--color-warning-soft);
  color: var(--color-warning);
}

.lock {
  /* The popover sits in the end-aligned, nowrap actions cell. */
  white-space: normal;
  text-align: start;
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.lock__title {
  font-weight: var(--font-weight-medium);
}
</style>
