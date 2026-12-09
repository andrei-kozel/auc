<script setup lang="ts">
import { onBeforeUnmount } from 'vue'
import SettleRedemptionsDialog from '@/features/redemptions/components/SettleRedemptionsDialog.vue'
import { useSettleStore } from '@/features/redemptions/settle'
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

// Leaving signed-in routes for a public page unmounts AppChrome: stop any open settle dialog's
// socket hold and pending preview refreshes so `/api/v1` stays quiet on public routes.
const settle = useSettleStore()
onBeforeUnmount(() => settle.reset())
</script>

<template>
  <!-- An end on the wheel page often navigates on before the streamer settles. -->
  <SettleRedemptionsDialog />
</template>
