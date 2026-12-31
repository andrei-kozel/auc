<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AModal } from '@/shared/ui'

/** Asks before a game is given up (M7). */
const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ confirm: [] }>()

const { t } = useI18n()

function confirm() {
  open.value = false
  emit('confirm')
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('wheelGame.giveUpTitle')"
    :description="t('wheelGame.giveUpBody')"
    :close-label="t('wheel.close')"
    icon="flag"
    icon-tone="warning"
    initial-focus="[data-test='game-keep']"
  >
    <template #footer="{ close }">
      <AButtonRow stack align="end">
        <AButton variant="secondary" data-test="game-keep" @click="close">
          {{ t('wheelGame.keepPlaying') }}
        </AButton>
        <AButton
          variant="danger-solid"
          icon-start="flag"
          data-test="game-give-up-confirm"
          @click="confirm"
        >
          {{ t('wheelGame.giveUpConfirm') }}
        </AButton>
      </AButtonRow>
    </template>
  </AModal>
</template>
