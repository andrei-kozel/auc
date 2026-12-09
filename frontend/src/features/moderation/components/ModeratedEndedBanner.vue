<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABanner } from '@/shared/ui'
import type { Winner } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { winnerChances } from '@/features/history/winnerFacts'

/**
 * The moderated auction ended (M4-08): who won, in the streamer's display (amounts hidden with
 * Hide amounts, PD-15), and that the page opens the next auction by itself. Ended auctions'
 * history is the streamer's (PD-16), so there is no history link.
 */
const props = defineProps<{
  winner: Winner | undefined
  hideAmounts: boolean
  showChances: boolean
  streamer: string
}>()

const { t } = useI18n()
const fmt = useFormat()
const chance = computed(() => winnerChances(props.winner))

const text = computed(() => {
  const winner = props.winner
  if (!winner?.lotName) return t('ended.noWinner')
  if (props.hideAmounts)
    return winner.method === 'wheel'
      ? t('ended.winnerWheelHidden', { name: winner.lotName })
      : t('ended.winnerHidden', { name: winner.lotName })
  if (winner.method === 'wheel' && props.showChances && chance.value)
    return t('ended.winnerWheel', {
      name: winner.lotName,
      amount: fmt.num(winner.total),
      chance: fmt.pct(chance.value.chance),
    })
  return t('ended.winner', { name: winner.lotName, amount: fmt.num(winner.total) })
})
</script>

<template>
  <ABanner
    :tone="winner?.lotName ? 'success' : 'info'"
    :icon="winner?.lotName ? 'trophy' : 'flag'"
    data-test="moderated-ended"
  >
    <strong>{{ t('ended.title') }}</strong>
    {{ text }}
    {{ t('moderating.endedReadonly', { name: streamer }) }}
  </ABanner>
</template>
