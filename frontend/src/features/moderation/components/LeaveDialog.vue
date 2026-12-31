<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { AButton, AModal } from '@/shared/ui'

/** "Stop moderating {name}?" (PD-23): the moderator removes themselves from the team. */
defineProps<{ name: string; busy?: boolean }>()
const emit = defineEmits<{ confirm: [] }>()
const open = defineModel<boolean>('open', { default: false })

const { t } = useI18n()
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('moderating.leaveTitle', { name })"
    :description="t('moderating.leaveDescription')"
    :close-label="t('moderating.close')"
    :persistent="busy"
    icon="log-out"
    icon-tone="danger"
    size="sm"
  >
    <template #footer="{ close }">
      <div class="leave__actions">
        <AButton variant="secondary" :disabled="busy" @click="close">
          {{ t('moderating.cancel') }}
        </AButton>
        <AButton
          variant="danger-solid"
          icon-start="log-out"
          :loading="busy"
          data-test="leave-confirm"
          @click="emit('confirm')"
        >
          {{ t('moderating.leaveConfirm') }}
        </AButton>
      </div>
    </template>
  </AModal>
</template>

<style scoped>
.leave__actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--space-2);
}
</style>
