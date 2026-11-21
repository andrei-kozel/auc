<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { ABanner, AButton } from '@/shared/ui'
import { useSettingsStore } from '../store'

/**
 * Explains why amounts and chances are masked when the settings could not be loaded
 * (effectiveHideAmounts stays on), and retries loading them.
 */
const { t } = useI18n()
const store = useSettingsStore()

function retry() {
  void store.load().catch(() => {})
}
</script>

<template>
  <ABanner v-if="store.status === 'error'" tone="warning" compact data-test="settings-failed">
    {{ t('settings.hiddenUntilLoaded') }}
    <template #actions>
      <AButton variant="secondary" size="sm" @click="retry">{{ t('common.retry') }}</AButton>
    </template>
  </ABanner>
</template>
