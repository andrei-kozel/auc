<script setup lang="ts">
import { computed, onMounted, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { api } from '@/shared/api/http'
import type { AuctionList, AuctionSummary } from '@/shared/api/generated/dto'

/**
 * One line under "No live auction": how the last one ended (PG-10), so that a reload does not take
 * the winner away. Nothing while it loads or when it cannot be read: History has it too.
 */
const { t } = useI18n()
const last = shallowRef<AuctionSummary>()

onMounted(async () => {
  try {
    const list = await api.get<AuctionList>('/api/v1/auctions?status=ended&limit=1')
    last.value = list?.items?.[0]
  } catch {
    // The page works without it.
  }
})

const text = computed(() => {
  if (!last.value) return ''
  const lot = last.value.winner?.lotName
  return lot ? t('board.lastWinner', { name: lot }) : t('board.lastNoWinner')
})
</script>

<template>
  <RouterLink v-if="last" :to="`/history/${last.id}`" class="last-auction" data-test="last-auction">
    {{ text }}
  </RouterLink>
</template>

<style scoped>
/* A line of its own, however short: not beside the button. */
.last-auction {
  display: inline-flex;
  flex: 1 0 100%;
  align-items: center;
  justify-content: center;
  min-height: var(--touch-target-min);
  color: var(--color-text);
  overflow-wrap: anywhere;
}
</style>
