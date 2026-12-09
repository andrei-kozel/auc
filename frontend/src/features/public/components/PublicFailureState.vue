<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { AButton, AEmptyState, type IconName } from '@/shared/ui'
import type { PublicFailure } from '../errors'

/** Why a public page shows nothing: private, unavailable, unknown, or a failed request. */
const props = defineProps<{
  failure: PublicFailure
  /** For `other`: the API's own wording (network, busy…). */
  detail?: string
  /** For `auctionNotFound`: link back to the streamer's page. */
  handle?: string
}>()
const emit = defineEmits<{ retry: [] }>()
const { t } = useI18n()
const router = useRouter()

const view = computed<{ title: string; description: string; icon: IconName }>(() => {
  switch (props.failure) {
    case 'private':
      return {
        title: t('public.private.title'),
        description: t('public.private.body'),
        icon: 'lock',
      }
    case 'unavailable':
      return {
        title: t('public.unavailable.title'),
        description: t('public.unavailable.body'),
        icon: 'eye-off',
      }
    case 'notFound':
      return {
        title: t('public.notFound.title'),
        description: t('public.notFound.body'),
        icon: 'search',
      }
    case 'auctionNotFound':
      return {
        title: t('public.auctionNotFound.title'),
        description: t('public.auctionNotFound.body'),
        icon: 'search',
      }
    default:
      return {
        title: t('public.loadFailed'),
        description: props.detail ?? '',
        icon: 'wifi-off',
      }
  }
})
</script>

<template>
  <section class="failure" data-test="public-failure" :data-failure="failure">
    <AEmptyState
      :title="view.title"
      :description="view.description || undefined"
      :icon="view.icon"
      :heading-level="1"
    >
      <AButton v-if="failure === 'other'" variant="secondary" @click="emit('retry')">{{
        t('common.retry')
      }}</AButton>
      <AButton
        v-else-if="failure === 'auctionNotFound' && handle"
        variant="secondary"
        @click="router.push(`/@${handle}`)"
        >{{ t('public.allAuctions') }}</AButton
      >
    </AEmptyState>
  </section>
</template>

<style scoped>
.failure {
  border-radius: var(--radius-xl);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}
</style>
