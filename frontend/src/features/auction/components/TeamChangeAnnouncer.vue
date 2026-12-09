<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuctionStore } from '../store'
import { useActorBadges, type TeamChange } from '../useActorBadges'

/**
 * Tells screen readers, politely, what a teammate just changed (M4-07): the badges on rows and
 * cards are visual and short-lived. Twitch changes are not announced (the queue would talk over
 * the stream); the event log has every change.
 */
const { t } = useI18n()
const store = useAuctionStore()
const badges = useActorBadges()

/** Worded when the change arrives: a later rename must not re-announce an old change. */
const text = ref('')
const id = ref(0)
watch(
  () => badges.lastTeamChange,
  (change) => {
    text.value = change ? describe(change) : ''
    id.value = change?.id ?? 0
  },
)

function describe(change: TeamChange): string {
  const name = change.badge.name ?? t('badges.someone')
  const [first] = change.lotIds
  if (change.lotIds.length === 1 && first) {
    const lot = store.lotById(first)
    if (lot) return t('badges.announceLot', { name, number: lot.number, lot: lot.name })
  }
  if (change.lotIds.length > 0)
    return t('badges.announceLots', { name, n: change.lotIds.length }, change.lotIds.length)
  return t('badges.announceQueue', { name, n: change.queueBids }, change.queueBids)
}
</script>

<template>
  <p class="a-visually-hidden" role="status" aria-live="polite" data-test="team-change-status">
    <span v-if="text" :key="id">{{ text }}</span>
  </p>
</template>
