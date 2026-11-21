<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    /** text 12 px line · pill 22 px · circle · block (any size) */
    shape?: 'text' | 'pill' | 'circle' | 'block'
    width?: string
    height?: string
  }>(),
  { shape: 'text', width: undefined, height: undefined },
)

const defaults = { text: '12px', pill: '22px', circle: '36px', block: '72px' } as const
const style = computed(() => ({
  width: props.width ?? (props.shape === 'circle' ? defaults.circle : '100%'),
  height: props.height ?? defaults[props.shape],
}))
</script>

<template>
  <span class="a-skeleton" :class="`a-skeleton--${shape}`" :style="style" aria-hidden="true" />
</template>

<style scoped>
.a-skeleton {
  display: block;
  flex: none;
  max-width: 100%;
  border-radius: var(--radius-xs);
  background: var(--color-surface-3);
  animation: a-shimmer var(--duration-shimmer) var(--ease-in-out) infinite;
}

.a-skeleton--pill,
.a-skeleton--circle {
  border-radius: var(--radius-pill);
}

.a-skeleton--block {
  border-radius: var(--radius-inner);
}
</style>
