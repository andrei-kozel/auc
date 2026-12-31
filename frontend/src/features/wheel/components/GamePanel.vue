<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { AButton } from '@/shared/ui'

/**
 * In the free corner beside the wheel of a wide window (DT-02): the controls of a game that are
 * not the next round itself. The round and what it changed stand in the other corner, the format
 * is chosen in the spin settings.
 */
defineProps<{
  running: boolean
  /** The lots changed under the game: it cannot go on. */
  stale: boolean
  /** This tab plays the next rounds by itself. */
  auto: boolean
  givingUp: boolean
}>()
const emit = defineEmits<{ toggleAuto: []; giveUp: []; showAll: [] }>()

const { t } = useI18n()
</script>

<template>
  <AButton
    v-if="running && !stale"
    size="sm"
    variant="secondary"
    :icon-start="auto ? 'pause' : 'play'"
    data-test="game-auto"
    @click="emit('toggleAuto')"
  >
    {{ auto ? t('wheelGame.autoPause') : t('wheelGame.autoPlay') }}
  </AButton>
  <AButton
    v-if="running"
    size="sm"
    variant="ghost"
    icon-start="flag"
    :loading="givingUp"
    data-test="game-give-up"
    @click="emit('giveUp')"
  >
    {{ t('wheelGame.giveUp') }}
  </AButton>
  <AButton
    v-else
    size="sm"
    variant="secondary"
    icon-start="undo"
    data-test="game-show-all"
    @click="emit('showAll')"
  >
    {{ t('wheelGame.showAll') }}
  </AButton>
</template>
