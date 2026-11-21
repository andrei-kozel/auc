<script setup lang="ts">
import { computed } from 'vue'
import type { IconName } from '../../icons/icons'
import ABadge from '../ABadge/ABadge.vue'
import type { Tone } from '../types'

export type PillStatus = 'active' | 'reconnecting' | 'error' | 'idle' | 'info'

const props = withDefaults(
  defineProps<{
    status: PillStatus
    /** md 24 px (inline, e.g. timer "Running") · lg 32 px (integration status) */
    size?: 'md' | 'lg'
  }>(),
  { size: 'lg' },
)

const look = computed<{ tone: Tone; icon?: IconName; dot?: 'solid' | 'hollow' }>(() => {
  switch (props.status) {
    case 'active':
      return { tone: 'success', dot: 'solid' }
    case 'reconnecting':
      return { tone: 'warning', icon: 'refresh' }
    case 'error':
      return { tone: 'danger', icon: 'alert-triangle' }
    case 'info':
      return { tone: 'info', dot: 'solid' }
    default:
      return { tone: 'neutral', dot: 'hollow' }
  }
})
</script>

<template>
  <ABadge :tone="look.tone" :icon="look.icon" :dot="look.dot" :size="size"><slot /></ABadge>
</template>
