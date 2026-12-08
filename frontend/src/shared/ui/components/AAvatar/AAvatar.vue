<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { initials } from './initials'

export type AvatarSize = 'xs' | 'sm' | 'md' | 'lg'
export type AvatarTone = 'accent' | 'soft' | 'info' | 'neutral'

const props = withDefaults(
  defineProps<{
    /** Display name; used for initials and as the accessible name. */
    name: string
    src?: string
    /** Overrides the initials, e.g. "+3" for an overflow counter. */
    text?: string
    /** xs 22 · sm 28 · md 36 · lg 56 */
    size?: AvatarSize
    tone?: AvatarTone
    /** Ring in the surface colour, for stacked groups. */
    ring?: boolean
    /** Hide from assistive tech when the name is already next to it. */
    decorative?: boolean
  }>(),
  { src: undefined, text: undefined, size: 'md', tone: 'soft' },
)

const failed = ref(false)
watch(
  () => props.src,
  () => (failed.value = false),
)
const label = computed(() => props.text ?? initials(props.name))
</script>

<template>
  <span
    class="a-avatar"
    :class="[`a-avatar--${size}`, `a-avatar--${tone}`, { 'a-avatar--ring': ring }]"
    :role="decorative ? undefined : 'img'"
    :aria-label="decorative ? undefined : name"
    :aria-hidden="decorative ? 'true' : undefined"
  >
    <img v-if="src && !failed" :src="src" alt="" class="a-avatar__img" @error="failed = true" />
    <span v-else aria-hidden="true">{{ label }}</span>
  </span>
</template>

<style scoped>
.a-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: 36px;
  height: 36px;
  overflow: hidden;
  border-radius: var(--radius-pill);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  line-height: 1;
  user-select: none;
}

.a-avatar--xs {
  width: 22px;
  height: 22px;
  font-size: var(--font-size-2xs);
}

.a-avatar--sm {
  width: 28px;
  height: 28px;
  font-size: var(--font-size-xs);
}

.a-avatar--lg {
  width: 56px;
  height: 56px;
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-semibold);
}

.a-avatar--accent {
  background: var(--color-accent);
  color: var(--color-on-accent);
}

.a-avatar--soft {
  background: var(--color-accent-soft);
  color: var(--color-accent-fg);
}

.a-avatar--info {
  background: var(--color-info-soft);
  color: var(--color-info);
}

.a-avatar--neutral {
  background: var(--color-surface-3);
  color: var(--color-text-2);
}

.a-avatar--ring {
  border: var(--border-width-strong) solid var(--color-surface);
}

.a-avatar__img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
</style>
