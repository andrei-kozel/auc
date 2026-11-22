<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { ABanner, AButton } from '@/shared/ui'
import { twitchConnectUrl, useIntegrationsStore } from '../store'

/**
 * App-wide banner (M3-01, M3-07): Twitch channel points stopped because the token was revoked
 * or scopes are missing (`needs_reauth`). Reconnect comes back to the same page.
 */
const { t } = useI18n()
const route = useRoute()
const store = useIntegrationsStore()

onMounted(() => {
  void store.ensureLoaded().catch(() => {})
})

const href = computed(() => twitchConnectUrl(route?.fullPath ?? '/settings#twitch'))
</script>

<template>
  <ABanner v-if="store.needsReauth" tone="danger" icon="plug" data-test="reauth-banner">
    {{ t('integrations.reauthBanner', { app: t('app.name') }) }}
    <template #actions>
      <AButton variant="secondary" size="sm" :href="href" data-test="reauth-reconnect">{{
        t('integrations.reconnect')
      }}</AButton>
    </template>
  </ABanner>
</template>
