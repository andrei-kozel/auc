<script setup lang="ts">
import SettleRedemptionsDialog from '@/features/redemptions/components/SettleRedemptionsDialog.vue'
import { useIntegrationsApp } from '@/features/integrations/useIntegrationsApp'
import { useImportResult } from '@/features/moderators/useImportResult'
import { useSignOutReset } from './useSignOutReset'

/**
 * The signed-in app's app-wide pieces (App.vue mounts them on every route but the public pages,
 * m5-design §9.2): they read account stores and can call `/api/v1`, which a public page never
 * does. Loaded as its own chunk so the public pages do not download them.
 */
useIntegrationsApp()
useImportResult()
useSignOutReset()
</script>

<template>
  <!-- An end on the wheel page often navigates on before the streamer settles. -->
  <SettleRedemptionsDialog />
</template>
