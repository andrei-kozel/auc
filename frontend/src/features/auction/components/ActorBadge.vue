<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ABadge } from '@/shared/ui'
import type { ActorBadge as Badge } from '../useActorBadges'

/**
 * "Edited by …" on a lot row or bid card for a few seconds (M4-07, design prompt: "edited by
 * mod_anna" flash). Screen readers read "Changed by Bob"; the name is truncated, the full name
 * is in the title. Renders nothing without a badge.
 */
const props = defineProps<{ badge?: Badge }>()

const { t } = useI18n()

const name = computed(() =>
  props.badge?.kind === 'integration'
    ? t('badges.twitch')
    : (props.badge?.name ?? t('badges.someone')),
)
</script>

<template>
  <ABadge
    v-if="badge"
    class="actor-badge"
    :tone="badge.kind === 'integration' ? 'accent' : 'info'"
    size="sm"
    pulse
    :title="t('badges.changedBy', { name })"
    :data-kind="badge.kind"
    data-test="actor-badge"
  >
    <span class="a-visually-hidden">{{ t('badges.changedBy', { name }) }}</span>
    <span class="actor-badge__name" aria-hidden="true">{{ name }}</span>
  </ABadge>
</template>

<style scoped>
.actor-badge {
  position: relative;
  max-width: 14ch;
}

.actor-badge__name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
</style>
