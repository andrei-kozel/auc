<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { ABanner, AButton } from '@/shared/ui'
import type { ConnectionStatus } from '@/shared/api/ws'
import { useAuthStore } from '@/features/auth/store'

/** Board banner for a lost, ended or refused realtime connection (design: States). */
const props = defineProps<{ status: ConnectionStatus }>()
const emit = defineEmits<{ retry: [] }>()

const { t } = useI18n()
const auth = useAuthStore()
const route = useRoute()
const app = computed(() => t('app.name'))
</script>

<template>
  <ABanner
    v-if="props.status === 'reconnecting'"
    tone="warning"
    icon="wifi-off"
    data-test="banner-reconnecting"
  >
    {{ t('connection.reconnectingBanner', { app }) }}
    <template #actions>
      <AButton variant="secondary" size="sm" icon-start="refresh" @click="emit('retry')">
        {{ t('connection.retryNow') }}
      </AButton>
    </template>
  </ABanner>
  <ABanner
    v-else-if="props.status === 'unauthorized'"
    tone="danger"
    data-test="banner-unauthorized"
  >
    {{ t('connection.unauthorizedBanner') }}
    <template #actions>
      <AButton variant="danger-solid" size="sm" @click="auth.login(route.fullPath)">
        {{ t('connection.login') }}
      </AButton>
    </template>
  </ABanner>
  <ABanner v-else-if="props.status === 'forbidden'" tone="danger" data-test="banner-forbidden">
    {{ t('connection.forbiddenBanner') }}
  </ABanner>
</template>
