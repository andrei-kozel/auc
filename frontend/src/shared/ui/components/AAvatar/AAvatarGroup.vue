<script setup lang="ts">
import { computed } from 'vue'
import AAvatar, { type AvatarSize, type AvatarTone } from './AAvatar.vue'

export interface AvatarItem {
  name: string
  src?: string
  tone?: AvatarTone
}

const props = withDefaults(
  defineProps<{
    items: AvatarItem[]
    /** Accessible name for the group, e.g. "5 moderators". */
    label: string
    max?: number
    size?: AvatarSize
  }>(),
  { max: 3, size: 'md' },
)

const visible = computed(() => props.items.slice(0, props.max))
const rest = computed(() => Math.max(0, props.items.length - props.max))
</script>

<template>
  <span class="a-avatar-group" role="group" :aria-label="label">
    <AAvatar
      v-for="(item, index) in visible"
      :key="`${index}:${item.name}`"
      :name="item.name"
      :src="item.src"
      :tone="item.tone"
      :size="size"
      ring
      decorative
    />
    <AAvatar
      v-if="rest"
      :name="`+${rest}`"
      :text="`+${rest}`"
      tone="neutral"
      :size="size"
      ring
      decorative
    />
  </span>
</template>

<style scoped>
.a-avatar-group {
  display: inline-flex;
}

/* The rings touch, the letters stay whole. */
.a-avatar-group > :not(:first-child) {
  margin-left: calc(-1 * var(--space-1));
}
</style>
