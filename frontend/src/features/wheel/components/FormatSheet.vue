<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { AButton, AModal } from '@/shared/ui'
import type { WheelOptions } from '../useWheelOptions'
import FormatPicker from './FormatPicker.vue'

/** How to play the next spin, opened from the phone's bar. Every choice counts at once. */
const open = defineModel<boolean>('open', { default: false })
defineProps<{ options: WheelOptions; locked?: boolean }>()
const emit = defineEmits<{ change: [patch: Partial<WheelOptions>] }>()

const { t } = useI18n()
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('wheelGame.format.label')"
    :close-label="t('wheel.close')"
    initial-focus="[data-test='game-format'] [aria-checked='true']"
  >
    <FormatPicker :options="options" :locked="locked" @change="emit('change', $event)" />
    <template #footer="{ close }">
      <AButton block data-test="format-done" @click="close">
        {{ t('wheelGame.bar.done') }}
      </AButton>
    </template>
  </AModal>
</template>
