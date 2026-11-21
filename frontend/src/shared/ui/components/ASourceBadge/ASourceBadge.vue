<script setup lang="ts">
import { computed } from 'vue'
import ABadge from '../ABadge/ABadge.vue'

/**
 * Bid source marker. The dot colour per source is presentation only; the label comes from
 * the caller (i18n). Unknown sources get the neutral dot.
 */
const props = defineProps<{
  source: string
  label: string
}>()

const dotColors: Record<string, string> = {
  twitch: 'var(--color-accent-2)',
  donationalerts: 'var(--color-warning)',
  donatepay: 'var(--color-info)',
  manual: 'var(--color-text-3)',
}

const dot = computed(() => dotColors[props.source] ?? 'var(--color-text-3)')
</script>

<template>
  <ABadge variant="surface" size="sm" dot="solid" :dot-color="dot">{{ label }}</ABadge>
</template>
