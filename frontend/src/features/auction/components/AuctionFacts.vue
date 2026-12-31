<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { AChip } from '@/shared/ui'
import { chipType } from '../auctionTypes'
import { useAuctionStore } from '../store'
import type { useAuctionHeader } from '../useAuctionHeader'
import type { ModeratedBoard } from '../moderated'

/**
 * Above the actions of the header's "⋯", on a desktop and a phone: what the header had to shorten
 * or leave out. The whole name, whose board it is, the counts and the connection.
 */
defineProps<{ header: ReturnType<typeof useAuctionHeader>; moderated?: ModeratedBoard }>()

const { t } = useI18n()
const store = useAuctionStore()
</script>

<template>
  <p class="auction-facts__name">{{ header.meta.value?.name }}</p>
  <p v-if="moderated" class="auction-facts__line">
    {{ t('moderating.streamerBoard', { name: moderated.streamer }) }} · {{ moderated.role }}
  </p>
  <p class="auction-facts__line a-num">
    {{ store.isLive ? t('topBar.live') : t('topBar.ended') }} · {{ header.metaText.value }}
  </p>
  <p v-if="store.isLive" class="auction-facts__line" data-test="connection-pill">
    {{ t('topBar.connectionLabel', { status: header.connection.value.text }) }}
  </p>
  <AChip v-if="!header.canRetype.value" :type="chipType(header.meta.value?.type)">{{
    header.typeText.value
  }}</AChip>
</template>

<style scoped>
.auction-facts__name {
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.auction-facts__line {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  overflow-wrap: anywhere;
}
</style>
