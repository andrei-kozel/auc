<script setup lang="ts">
import { RouterView } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AToastRegion from './shared/ui/components/AToast/AToastRegion.vue'
import SettleRedemptionsDialog from './features/redemptions/components/SettleRedemptionsDialog.vue'
import { useIntegrationsApp } from './features/integrations/useIntegrationsApp'
import { useSettingsSession } from './features/settings/useSettingsSession'

const { t } = useI18n()
useIntegrationsApp()
useSettingsSession()
</script>

<template>
  <RouterView />
  <!-- App-wide: an end on the wheel page often navigates on before the streamer settles. -->
  <SettleRedemptionsDialog />
  <AToastRegion :dismiss-label="t('toast.dismiss')" :label="t('toast.region')" />
</template>
